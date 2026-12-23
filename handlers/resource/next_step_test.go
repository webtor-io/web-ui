package resource

import (
	"html"
	"html/template"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/onboarding"
)

// The card a download opens (partials/next_step/download.html): the server
// renders it hidden, for its script to show. The control group gets an
// empty marker in its place.
func TestAfterDownloadCard(t *testing.T) {
	tpl := resourceTemplates(t)
	funcs := intentFuncs(t)
	tr := funcs["t"].(func(string, string) string)
	text := func(key string) string { return template.HTMLEscapeString(tr("ru", key)) }

	member := signedIn
	guest := &auth.User{}
	stremio := onboarding.Step{Key: onboarding.StepStremio, TitleKey: "onboarding.stremio.title",
		DescKey: "onboarding.stremio.desc", CTAKey: "onboarding.stremio.cta", Path: "/profile", Fragment: "#stremio"}
	save := onboarding.Step{Key: onboarding.StepSave}
	signIn := onboarding.Step{Key: onboarding.StepSignIn}

	render := func(u *auth.User, arm string, main *onboarding.Step, quiet ...onboarding.Step) (page, card string) {
		gd := intentPage("", false)
		gd.NextDownload = onboarding.NextSteps{Main: main, Quiet: quiet}
		ctx := pageContext("ru", gd)
		ctx.User, ctx.Arm, ctx.Path = u, arm, "/"+intentHash
		return execute(t, tpl, "main", ctx), execute(t, tpl, "next_step/download", ctx)
	}
	// placed: above the file card and the list.
	placed := func(name, page string) {
		t.Helper()
		i, content := strings.Index(page, `id="next-step-download"`), strings.Index(page, `id="content"`)
		if i < 0 || content < 0 || i > content {
			t.Errorf("%s: card at %d, #content at %d", name, i, content)
		}
	}
	tag := func(name, card, pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindString(card)
		if m == "" {
			t.Fatalf("%s: no %s:\n%s", name, pattern, card)
		}
		return m
	}
	has := func(name, s string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("%s: no %q:\n%s", name, w, s)
			}
		}
	}
	hasNot := func(name, s string, want ...string) {
		t.Helper()
		for _, w := range want {
			if strings.Contains(s, w) {
				t.Errorf("%s: has %q:\n%s", name, w, s)
			}
		}
	}
	// treatment holds for every card shown: hidden until the script, no
	// display class to beat the attribute, events that name their step.
	treatment := func(name, page, card, mainKey string, actions ...string) {
		t.Helper()
		placed(name, page)
		root := tag(name, card, `<div id="next-step-download"[^>]*>`)
		has(name, root, ` hidden>`, `max-sm:[&_.btn]:min-h-11`, `data-hint="next-step"`, `data-dismiss-key="next-step-download-`+mainKey+`-dismissed"`)
		if regexp.MustCompile(`[" ](flex|grid|block)[" ]`).MatchString(root) {
			t.Errorf("%s: a display class beats hidden: %s", name, root)
		}
		if first := regexp.MustCompile(`data-step="([^"]*)"`).FindStringSubmatch(card); first == nil || first[1] != mainKey {
			t.Errorf("%s: the first step is %v, want %s", name, first, mainKey)
		}
		for _, block := range regexp.MustCompile(`<div data-step=[^>]*>`).FindAllString(card, -1) {
			step := regexp.MustCompile(`data-step="([^"]*)"`).FindStringSubmatch(block)[1]
			has(name, block, `data-umami-impression="next-step-shown"`, `data-umami-impression-step="`+step+`"`,
				`data-umami-impression-surface="download"`, `data-umami-impression-arm="treatment"`, `data-impression-scope="visit"`)
			hasNot(name, block, `class=`)
		}
		var got []string
		for _, el := range regexp.MustCompile(`<(a|button) [^>]*>`).FindAllString(card, -1) {
			if strings.Contains(el, "data-umami-event=") {
				has(name, el, `data-umami-event="next-step-click"`, `data-umami-event-step="`,
					`data-umami-event-surface="download"`, `data-umami-event-arm="treatment"`)
				got = append(got, regexp.MustCompile(`data-umami-event-action="([^"]*)"`).FindStringSubmatch(el)[1])
			} else {
				t.Errorf("%s: no event on %s", name, el)
			}
		}
		if !slices.Equal(got, actions) {
			t.Errorf("%s: actions %v, want %v", name, got, actions)
		}
		hasNot(name, card, text("onboarding.whatsNext"))
		// The live region: empty, and before the card, whose hidden would hide it.
		said, _, _ := strings.Cut(card, `<div id="next-step-download"`)
		has(name, said, `<p class="sr-only" role="status" data-next-step-announce></p>`)
	}
	signInLink := func(name, card string) {
		t.Helper()
		a := tag(name, card, `<a [^>]*href="[^"]*/login[^"]*"[^>]*>`)
		l, err := url.Parse(html.UnescapeString(regexp.MustCompile(`href="([^"]*)"`).FindStringSubmatch(a)[1]))
		if err != nil {
			t.Fatal(err)
		}
		if l.Path != "/ru/login" || l.Query().Get("from") != "library" || l.Query().Get("return-url") != "/ru/"+intentHash {
			t.Errorf("%s: %s", name, l)
		}
	}

	page, card := render(guest, nextstep.ArmTreatment, &save)
	treatment("guest save", page, card, "save", "save", "not-now", "sign-in", "later")
	has("guest save", card, `action="/ru/lib/add"`, `data-async-target="#library-button"`, `value="`+intentHash+`"`,
		text("nextStep.download.title"), text("nextStep.download.textGuest"), text("guestLibrary.banner.compact"))
	hasNot("guest save", card, "_csrf", text("nextStep.download.text")+"<")
	second := tag("guest save", card, `<div data-step="sign-in"[^>]*>`)
	has("guest save: sign-in", second, ` hidden`, `data-dismiss-key="next-step-download-sign-in-dismissed"`)
	signInLink("guest save", card)
	asyncLinks(t, "guest save", card, 1)

	page, card = render(member, nextstep.ArmTreatment, &save, stremio)
	treatment("member save", page, card, "save", "save", "not-now", "open")
	has("member save", card, `action="/ru/lib/add"`, text("nextStep.download.text"))
	hasNot("member save", card, `data-step="sign-in"`, text("guestLibrary.banner.compact"), text("nextStep.download.textGuest"))
	quiet := tag("member save", card, `<a [^>]*href="/ru/profile#stremio"[^>]*>[^<]*</a>`)
	has("member save: quiet", quiet, "Смотрите на ТВ через Stremio", `data-umami-event-step="stremio"`, `data-umami-event-action="open"`)
	hasNot("member save: quiet", quiet, "data-async-target")

	page, card = render(member, nextstep.ArmTreatment, &stremio)
	treatment("member stremio", page, card, "stremio", "open", "not-now")
	has("member stremio", card, text("onboarding.stremio.title"), text("onboarding.stremio.desc"), "Настроить Stremio", `href="/ru/profile#stremio"`)
	hasNot("member stremio", card, "/lib/add", `data-step="sign-in"`, "data-async-target")

	page, card = render(guest, nextstep.ArmTreatment, &signIn)
	treatment("guest sign-in", page, card, "sign-in", "sign-in", "later")
	hasNot("guest sign-in", tag("guest sign-in", card, `<div data-step="sign-in"[^>]*>`), "hidden")
	hasNot("guest sign-in", card, "/lib/add")
	signInLink("guest sign-in", card)

	// The control group: the same data, the same step counted, nothing drawn.
	page, card = render(guest, nextstep.ArmControl, &save)
	placed("control", page)
	has("control", tag("control", card, `<div id="next-step-download"[^>]*>`), ` hidden`)
	has("control", card, `data-step="save"`, `data-umami-impression="next-step-shown"`, `data-umami-impression-step="save"`,
		`data-umami-impression-surface="download"`, `data-umami-impression-arm="control"`, `data-impression-scope="visit"`)
	hasNot("control", card, "data-hint", "data-dismiss-key", "/lib/add", "data-umami-event", "<a ", "<button", "<form", "<p",
		text("nextStep.download.title"), text("onboarding.whatsNext"))

	page, card = render(member, nextstep.ArmTreatment, nil)
	if strings.TrimSpace(card) != "" {
		t.Errorf("no step, a card:\n%s", card)
	}
	hasNot("no step", page, `id="next-step-download"`)

	// A view script starts on its parent (lib/av.js): that has to be the card.
	funcs["asset"] = func(p string) template.HTML { return template.HTML("[asset:" + p + "]") }
	alone, err := template.New("download.html").Funcs(funcs).ParseFiles("../../templates/partials/next_step/download.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, arm := range []string{nextstep.ArmTreatment, nextstep.ArmControl} {
		gd := intentPage("", false)
		gd.NextDownload = onboarding.NextSteps{Main: &save}
		ctx := pageContext("ru", gd)
		ctx.Arm = arm
		out := execute(t, alone, "next_step/download", ctx)
		if !regexp.MustCompile(`\[asset:next_step\.js\]\s*</div>\s*$`).MatchString(out) {
			t.Errorf("%s: the script is not the card's last child:\n%s", arm, out)
		}
	}
}
