package onboarding

import (
	"bytes"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// go build does not parse Go templates and the interesting branches only
// render for users in specific states, so the partial is exercised here
// directly: every locale, every checklist state. Two failure modes this
// catches that nothing else does — an unresolved translation key (the i18n
// helper returns the key verbatim, so a missing key surfaces as literal
// "onboarding." text in the output) and a branch no smoke test happens to hit.
//
// web.CtxData and web.LangURL are stubbed rather than imported: services/web
// pulls in the abuse-store and torrent-store protobufs, which collide at
// registration time and panic any test binary linking both. Stubbing keeps
// this package inside plain `go test ./...`. The stub langPath is deliberately
// distinctive so assertions below still prove the partial hands it the right
// arguments — prefixing itself belongs to web.LangURL and is tested there.

const partialPath = "../../templates/partials/onboarding_checklist.html"

type ctx struct {
	Lang string
	CSRF string
}

type ctxData struct {
	Ctx  *ctx
	Data *Checklist
}

func langPathStub(lang string, path string) string {
	return "[" + lang + "]" + path
}

func assetStub(name string) template.HTML {
	return template.HTML(`<script src="/assets/` + name + `"></script>`)
}

func newRenderer(t *testing.T) *template.Template {
	t.Helper()

	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))

	tmpl, err := template.New("onboarding_checklist.html").Funcs(template.FuncMap{
		"t":        h.T,
		"tp":       h.Tp,
		"tn":       h.Tn,
		"tnw":      h.Tnw,
		"langPath": langPathStub,
		"asset":    assetStub,
	}).ParseFiles(partialPath)
	if err != nil {
		t.Fatalf("failed to parse partial: %v", err)
	}
	return tmpl
}

func render(t *testing.T, tmpl *template.Template, lang string, cl *Checklist) string {
	t.Helper()
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "onboarding_checklist", &ctxData{
		Ctx:  &ctx{Lang: lang},
		Data: cl,
	}); err != nil {
		t.Fatalf("lang=%s: execute failed: %v", lang, err)
	}
	return buf.String()
}

func TestRenderAllLocalesAndStates(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	states := map[string]*models.OnboardingProgress{
		"fresh":       {CreatedAt: now.Add(-time.Hour)},
		"halfDone":    {CreatedAt: now.Add(-time.Hour), HasLibrary: true, HasVault: true},
		"stremioDone": {CreatedAt: now.Add(-time.Hour), HasStremio: true},
	}

	if len(i18n.SupportedLangs) == 0 {
		t.Fatal("no locales discovered")
	}

	for _, lang := range i18n.SupportedLangs {
		for name, p := range states {
			cl := build(p, true, paidUser, trialOn, nextstep.ArmControl, now)
			if cl == nil {
				t.Fatalf("state %q unexpectedly produced no checklist", name)
			}
			out := render(t, tmpl, lang, cl)

			if strings.Contains(out, "onboarding.") {
				t.Errorf("lang=%s state=%s: unresolved translation key in output:\n%s", lang, name, out)
			}
			if !strings.Contains(out, `id="onboarding-checklist"`) {
				t.Errorf("lang=%s state=%s: card did not render", lang, name)
			}
			// Every step except the always-done account row renders its own
			// link, and they all look alike.
			wantLinks := 0
			for _, st := range cl.Steps {
				if st.Path != "" {
					wantLinks++
				}
			}
			if got := strings.Count(out, "data-umami-event="); got != wantLinks {
				t.Errorf("lang=%s state=%s: expected %d links, got %d", lang, name, wantLinks, got)
			}
			// The collapse control must ship with the card, otherwise the
			// toggle silently does nothing.
			if !strings.Contains(out, "data-checklist-toggle") {
				t.Errorf("lang=%s state=%s: collapse toggle missing", lang, name)
			}
			if !strings.Contains(out, "onboarding_checklist.js") {
				t.Errorf("lang=%s state=%s: collapse script not loaded", lang, name)
			}
			// Fragment links must never be async: async navigation swaps
			// #main and drops the fragment, landing the user at the top of
			// the profile page instead of the Stremio block.
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, "#stremio") && strings.Contains(line, "data-async-target") {
					t.Errorf("lang=%s state=%s: fragment link must not be async: %s", lang, name, strings.TrimSpace(line))
				}
			}
		}
	}
}

func TestRenderNilChecklistProducesNothing(t *testing.T) {
	tmpl := newRenderer(t)
	// Whoever has no checklist to see renders a nil one; it must come out
	// empty rather than panic or leave an empty bordered card behind.
	if out := render(t, tmpl, "en", nil); strings.TrimSpace(out) != "" {
		t.Errorf("expected empty output for a nil checklist, got:\n%s", out)
	}
}

// The fragment has to be appended outside langPath — passing "/profile#stremio"
// through it would prefix the wrong string and break non-default locales.
func TestRenderAppendsFragmentOutsideLangPath(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	cl := build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}, true, paidUser, trialOn, nextstep.ArmControl, now)
	out := render(t, tmpl, "ru", cl)

	if !strings.Contains(out, `href="[ru]/profile#stremio"`) {
		t.Errorf("expected the fragment appended after langPath, got:\n%s", out)
	}
}

// All four sections are reachable at once — no step waits on another.
func TestRenderLinksEverySection(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	out := render(t, tmpl, "en", build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}, true, paidUser, trialOn, nextstep.ArmControl, now))
	for _, want := range []string{
		`data-umami-event="onboarding-library"`,
		`data-umami-event="onboarding-discover"`,
		`data-umami-event="onboarding-vault"`,
		`data-umami-event="onboarding-stremio"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing link: %s", want)
		}
	}
	for _, want := range []string{`href="[en]/lib/"`, `href="[en]/discover"`, `href="[en]/vault"`, `href="[en]/profile#stremio"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing destination: %s", want)
		}
	}
}

// A done step keeps the same three parts as an outstanding one; only its icon
// and title colour change.
func TestRenderDoneStepKeepsDescriptionAndLink(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	out := render(t, tmpl, "en", build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour), HasLibrary: true}, true, paidUser, trialOn, nextstep.ArmControl, now))
	if !strings.Contains(out, `data-umami-event="onboarding-library"`) {
		t.Error("a completed step must keep its link")
	}
}

// The free-tier card must show the PRO badge on the locked steps and must not
// offer them as links.
func TestRenderLockedStepsShowProBadgeAndQuietPlansLink(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	for _, lang := range i18n.SupportedLangs {
		cl := build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}, true, false, trialOn, nextstep.ArmControl, now)
		out := render(t, tmpl, lang, cl)

		if strings.Contains(out, "onboarding.") || strings.Contains(out, "offer.") {
			t.Errorf("lang=%s: unresolved translation key in the locked variant", lang)
		}
		// The trial invitation is a plural message rendered for the plan's
		// own trial length: with `t` instead of `tn` it prints "<no value>",
		// and with the wrong count the Slavic locales decline it wrongly.
		if strings.Contains(out, "<no value>") {
			t.Errorf("lang=%s: the trial CTA lost its count:\n%s", lang, out)
		}
		if lang == "en" && !strings.Contains(out, "Try free for 7 days") {
			t.Errorf("the trial CTA must quote the plan's trial length:\n%s", out)
		}
		if lang == "ru" && !strings.Contains(out, "Попробовать 7 дней бесплатно") {
			t.Errorf("ru: the trial CTA must use the plural form for 7:\n%s", out)
		}
		if strings.Count(out, ">PRO<") != 2 {
			t.Errorf("lang=%s: expected a PRO badge on both locked steps, got %d", lang, strings.Count(out, ">PRO<"))
		}
		// The section links are replaced by quiet /donate links, not dropped.
		for _, banned := range []string{`data-umami-event="onboarding-vault"`, `data-umami-event="onboarding-stremio"`} {
			if strings.Contains(out, banned) {
				t.Errorf("lang=%s: locked step must not link to its own section (%s)", lang, banned)
			}
		}
		for _, want := range []string{`data-umami-event="onboarding-pro-vault"`, `data-umami-event="onboarding-pro-stremio"`} {
			if !strings.Contains(out, want) {
				t.Errorf("lang=%s: locked step must offer the plans link (%s)", lang, want)
			}
		}
		// "Try free for 7 days" starts the trial: through /trial, with the
		// surface named, and as a full page load — async navigation cannot
		// follow the redirect to the provider's checkout.
		trialHref := `href="[` + lang + `]/trial?from=onboarding"`
		if got := strings.Count(out, trialHref); got != 2 {
			t.Errorf("lang=%s: expected 2 trial links, got %d:\n%s", lang, got, out)
		}
		if strings.Contains(out, `/donate"`) {
			t.Errorf("lang=%s: with a trial the locked rows must not detour via /donate", lang)
		}
		// In control a real button: a quiet grey link got 0 clicks from 219 free
		// users. Still not the pink accent, which belongs to the steps
		// the user can actually complete.
		for _, line := range strings.Split(out, "\n") {
			if !strings.Contains(line, trialHref) {
				continue
			}
			if strings.Contains(line, "text-w-pinkL") || strings.Contains(line, "btn-pink") {
				t.Errorf("lang=%s: the upsell must not take the steps' accent: %s", lang, strings.TrimSpace(line))
			}
			if !strings.Contains(line, "btn btn-xs btn-soft") {
				t.Errorf("lang=%s: the upsell must be a button, not a text link: %s", lang, strings.TrimSpace(line))
			}
			if strings.Contains(line, "data-async-target") {
				t.Errorf("lang=%s: the trial link must be a full page load: %s", lang, strings.TrimSpace(line))
			}
		}
		// No trial to start: the plans, as before, loaded in place.
		out = render(t, tmpl, lang, build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}, true, false, noTrial, nextstep.ArmControl, now))
		donateHref := `href="[` + lang + `]/donate" data-async-target="main"`
		if got := strings.Count(out, donateHref); got != 2 {
			t.Errorf("lang=%s: without a trial expected 2 async donate links, got %d:\n%s", lang, got, out)
		}
		if strings.Contains(out, "/trial") {
			t.Errorf("lang=%s: without a trial nothing may link to /trial", lang)
		}
		// The steps a free user can act on stay clickable.
		for _, want := range []string{`data-umami-event="onboarding-library"`, `data-umami-event="onboarding-discover"`} {
			if !strings.Contains(out, want) {
				t.Errorf("lang=%s: actionable step lost its link (%s)", lang, want)
			}
		}
	}
}

// Status is otherwise carried by icon and colour alone, which a screen reader
// cannot see. Every row must ship a text equivalent.
func TestRenderStatusHasTextEquivalent(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	out := render(t, tmpl, "en", build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour), HasLibrary: true}, true, false, trialOn, nextstep.ArmControl, now))
	// Five row statuses plus the progress counter's spoken form.
	if got := strings.Count(out, `class="sr-only"`); got != 6 {
		t.Errorf("expected 5 row statuses + 1 counter label, got %d", got)
	}
	for _, want := range []string{"Done:", "To do:", "Locked:"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing status text %q", want)
		}
	}
	// aria-label on a bare <span> is dropped (ARIA forbids naming role=generic),
	// so the digits are hidden and the sentence is sr-only text instead.
	if !strings.Contains(out, `<span class="sr-only">2 of 3 steps done</span>`) {
		t.Error("progress counter has no spoken form")
	}
	if !strings.Contains(out, `tabular-nums" aria-hidden="true">2/3<`) {
		t.Error("the bare digits must be hidden from assistive tech")
	}
}

// Without JS the toggle would be focusable and announced, yet do nothing, so it
// ships hidden and is revealed by script.
func TestRenderToggleIsHiddenUntilScriptRuns(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	out := render(t, tmpl, "en", build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}, true, true, trialOn, nextstep.ArmControl, now))
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "data-checklist-toggle") && !strings.Contains(line, "hidden") {
			t.Errorf("the toggle must render hidden: %s", strings.TrimSpace(line))
		}
	}
	// The inline snippet restores the collapsed state before paint.
	if !strings.Contains(out, "onboarding-checklist-collapsed") {
		t.Error("the pre-paint collapse snippet is missing")
	}
}

// The impression metric is the point of this round: the counts must reach the
// DOM, otherwise the module reports zeros and we would read "nobody sees it".
func TestRenderCarriesImpressionData(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)

	out := render(t, tmpl, "en", build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour), HasLibrary: true}, true, false, trialOn, nextstep.ArmControl, now))
	// Whitespace-tolerant: html/template pads numbers in attribute context.
	for attr, want := range map[string]string{"done": "2", "total": "3", "locked": "2"} {
		re := regexp.MustCompile(`data-onboarding-` + attr + `="\s*` + want + `\s*"`)
		if !re.MatchString(out) {
			t.Errorf("missing or wrong impression attribute %q (want %s)", attr, want)
		}
	}
}

// The card is a candidate for the page's one hint (docs/next_steps.md), except
// in control, which stays as it is. The id is the one the navbar's counter
// links to: the arbiter keeps a linked block.
func TestRenderIsAHintCandidate(t *testing.T) {
	tmpl := newRenderer(t)
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	root := regexp.MustCompile(`<div [^>]*id="onboarding-checklist"[^>]*>`)

	for arm, want := range map[string]bool{nextstep.ArmTreatment: true, nextstep.ArmControl: false} {
		out := render(t, tmpl, "en", build(&models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}, true, false, trialOn, arm, now))
		tag := root.FindString(out)
		if tag == "" {
			t.Fatalf("arm=%s: no card root:\n%s", arm, out)
		}
		if got := strings.Contains(tag, ` data-hint="onboarding"`); got != want {
			t.Errorf("arm=%s: a hint candidate %v, want %v: %s", arm, got, want, tag)
		}
	}
}

// Control keeps "Getting started"; treatment reads "What's next", on the card
// and in the navbar modal alike.
// The card has the look of every hint panel (docs/uikit.html §28), and neither
// it nor the modal has pink. The control arm's own look is pinned byte for byte
// in control_test.go.
func TestChecklistIsAHintPanel(t *testing.T) {
	tmpl := newRenderer(t)
	class := regexp.MustCompile(`class="([^"]*)"`)
	for _, name := range []string{"onboarding_checklist", "onboarding_checklist/modal"} {
		// One row done, the rest to do and locked.
		p, now := progress(24*time.Hour, true, false, false, false)
		cl := build(p, withVault, freeUser, trialOn, nextstep.ArmTreatment, now)
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, name, &ctxData{Ctx: &ctx{Lang: "en"}, Data: cl}); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if name == "onboarding_checklist" && !strings.Contains(out, "border border-w-cyan/30 bg-w-cyan/5") {
			t.Errorf("%s: no panel of the shared style", name)
		}
		// Every row with somewhere to go ends in the same link, locked or not.
		if links := strings.Count(out, `mt-2 text-w-cyan hover:underline"`); links != 4 || strings.Contains(out, "btn-xs") {
			t.Errorf("%s: %d links in the rows, want 4 and no buttons", name, links)
		}
		for _, m := range class.FindAllStringSubmatch(out, -1) {
			for _, c := range strings.Fields(m[1]) {
				// The outlined ghost's hover is the site's, not the panel's.
				if c == "btn-pink" || c == "btn-accent" || c == "btn-soft" || strings.Contains(c, "w-pink") && c != "hover:border-w-pink" {
					t.Errorf("%s: pink in a hint panel: %s", name, c)
				}
			}
		}
	}
}

func TestRenderTitleFollowsArm(t *testing.T) {
	tmpl := newRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	fresh := &models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}

	for _, lang := range i18n.SupportedLangs {
		// ">…<" keeps a short title from matching inside a row's text.
		title := func(key string) string { return ">" + template.HTMLEscapeString(h.T(lang, key)) + "<" }
		for arm, keys := range map[string][2]string{
			nextstep.ArmControl:   {"onboarding.title", "onboarding.whatsNext"},
			nextstep.ArmTreatment: {"onboarding.whatsNext", "onboarding.title"},
		} {
			cl := build(fresh, withVault, freeUser, trialOn, arm, now)
			card := render(t, tmpl, lang, cl)
			var modal bytes.Buffer
			if err := tmpl.ExecuteTemplate(&modal, "onboarding_checklist/modal", &ctxData{Ctx: &ctx{Lang: lang}, Data: cl}); err != nil {
				t.Fatalf("execute modal: %v", err)
			}
			for part, out := range map[string]string{"card": card, "modal": modal.String()} {
				if !strings.Contains(out, title(keys[0])) {
					t.Errorf("lang=%s arm=%s %s: missing the title %s", lang, arm, part, keys[0])
				}
				if strings.Contains(out, title(keys[1])) {
					t.Errorf("lang=%s arm=%s %s: must not show %s", lang, arm, part, keys[1])
				}
			}
			if !strings.Contains(card, `data-onboarding-arm="`+arm+`"`) {
				t.Errorf("lang=%s arm=%s: the card does not carry its arm", lang, arm)
			}
		}
	}
}

// The new wording is a new key: control keeps reading the old one.
func TestWhatsNextIsANewKey(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for lang, want := range map[string][2]string{
		"ru": {"Что дальше", "С чего начать"},
		"en": {"What's next", "Getting started"},
	} {
		got := [2]string{h.T(lang, "onboarding.whatsNext"), h.T(lang, "onboarding.title")}
		if got != want {
			t.Errorf("lang=%s: (whatsNext, title) = %q, want %q", lang, got, want)
		}
	}
}

// "Hide" is on the card and in the modal, in treatment only. The card's form
// draws the home page again; the modal's draws only the modal, so that the page
// it was opened on, with a playing video perhaps, stays as it is.
func TestHideFormFollowsArm(t *testing.T) {
	tmpl := newRenderer(t)
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	now := time.Date(2026, 7, 29, 12, 0, 0, 0, time.UTC)
	fresh := &models.OnboardingProgress{CreatedAt: now.Add(-time.Hour)}
	// around is the element that opens with tag last before at, up to end.
	around := func(out, tag, at, end string) string {
		i := strings.Index(out, at)
		if i < 0 {
			return ""
		}
		from := strings.LastIndex(out[:i], tag)
		if from < 0 {
			return ""
		}
		el, _, _ := strings.Cut(out[from:], end)
		return el
	}

	for _, lang := range i18n.SupportedLangs {
		// ">…<": the bare word is in the label of the collapse control too.
		hide := ">" + template.HTMLEscapeString(h.T(lang, "onboarding.hide")) + "<"
		if strings.Contains(hide, "onboarding.") {
			t.Fatalf("lang=%s: onboarding.hide has no text", lang)
		}
		for _, arm := range []string{nextstep.ArmTreatment, nextstep.ArmControl} {
			cl := build(fresh, withVault, freeUser, trialOn, arm, now)
			for name, part := range map[string]struct{ template, target, surface string }{
				"card":  {"onboarding_checklist", "main", "card"},
				"modal": {"onboarding_checklist/modal", "#onboarding-modal", "modal"},
			} {
				var buf bytes.Buffer
				if err := tmpl.ExecuteTemplate(&buf, part.template, &ctxData{Ctx: &ctx{Lang: lang, CSRF: "tok"}, Data: cl}); err != nil {
					t.Fatalf("lang=%s arm=%s %s: %v", lang, arm, name, err)
				}
				out := buf.String()
				if arm == nextstep.ArmControl {
					for _, no := range []string{"/onboarding/visibility", hide, "'submit'"} {
						if strings.Contains(out, no) {
							t.Errorf("lang=%s control %s: has %s", lang, name, no)
						}
					}
					continue
				}
				action := `action="[` + lang + `]/onboarding/visibility"`
				form := around(out, "<form", action, "</form>")
				if form == "" {
					t.Errorf("lang=%s %s: no form to %s", lang, name, action)
					continue
				}
				for _, want := range []string{
					`method="post"`,
					`data-async-target="` + part.target + `"`,
					`data-async-push-state="false"`,
					`name="_csrf" value="tok"`,
					`name="show" value="false"`,
				} {
					if !strings.Contains(form, want) {
						t.Errorf("lang=%s %s: the form lacks %s:\n%s", lang, name, want, form)
					}
				}
				event := `data-umami-event="onboarding-hide"`
				button := around(out, "<button", event, "/button>")
				for _, want := range []string{
					`type="submit"`,
					`data-umami-event-arm="treatment"`,
					`data-umami-event-surface="` + part.surface + `"`,
					hide,
				} {
					if !strings.Contains(button, want) {
						t.Errorf("lang=%s %s: the button lacks %s:\n%s", lang, name, want, button)
					}
				}
				if name == "card" {
					// main is drawn again around the reader, who stays where they are.
					if !strings.Contains(form, `data-async-no-scroll="true"`) || !strings.Contains(form, button) {
						t.Errorf("lang=%s card: scrolls to the top or has no button:\n%s", lang, form)
					}
				} else {
					// One row with "Close", at the other end of it: the button stands
					// in the "Close" form and submits the other one.
					if id := ` id="onboarding-hide-form"`; !strings.Contains(form, id) || !strings.Contains(button, ` form="onboarding-hide-form"`) {
						t.Errorf("lang=%s modal: the button does not submit the form:\n%s\n%s", lang, button, form)
					}
					_, after, _ := strings.Cut(around(out, "<form", event, "</form>"), hide)
					if !strings.Contains(after, ">"+h.T(lang, "onboarding.close")+"<") || !strings.Contains(button, "mr-auto") {
						t.Errorf("lang=%s modal: Hide is not left of Close in its row", lang)
					}
				}
				// It sends the answer to the home page; the card is there already.
				if got := strings.Contains(form, `name="surface" value="modal"`); got != (name == "modal") {
					t.Errorf("lang=%s %s: names the modal as its surface: %v", lang, name, got)
				}
			}
		}
	}
}
