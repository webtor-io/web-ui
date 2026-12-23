package profile

import (
	"bytes"
	"html"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/web"
)

func TestWhatsNextToggle(t *testing.T) {
	now := time.Now()
	user, done := &auth.User{}, &auth.User{OnboardingDoneAt: &now}
	settings, hidden := &models.UserSettings{}, &models.UserSettings{OnboardingHiddenAt: &now}
	for _, tc := range []struct {
		name string
		arm  string
		u    *auth.User
		us   *models.UserSettings
		want *WhatsNextToggle
	}{
		{"control", nextstep.ArmControl, user, settings, nil},
		{"control, hidden", nextstep.ArmControl, user, hidden, nil},
		{"done", nextstep.ArmTreatment, done, settings, nil},
		{"hidden", nextstep.ArmTreatment, user, hidden, &WhatsNextToggle{Shown: false}},
		{"shown", nextstep.ArmTreatment, user, settings, &WhatsNextToggle{Shown: true}},
	} {
		got := whatsNextToggle(tc.arm, tc.u, tc.us)
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// whatsNextTemplates parses the partial with body as the page around it.
func whatsNextTemplates(t *testing.T, body string) *template.Template {
	t.Helper()
	tmpl, err := template.New("page").Funcs(template.FuncMap{
		"t":           i18n.NewHelper(i18n.New(os.DirFS("../../locales"))).T,
		"langPath":    func(lang, p string) string { return "[" + lang + "]" + p },
		"withContext": (&web.Helper{}).WithContext,
		"has":         (&web.Helper{}).Has,
	}).Parse(body)
	if err == nil {
		tmpl, err = tmpl.ParseFiles("../../templates/partials/profile/whats_next.html")
	}
	if err != nil {
		t.Fatal(err)
	}
	return tmpl
}

func execute(t *testing.T, tmpl *template.Template, name string, data any) string {
	t.Helper()
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// The inline handler names this.checked, so the bare word is in every output.
var (
	checkedRe = regexp.MustCompile(`\schecked[\s>]`)
	labelRe   = regexp.MustCompile(`<label [^>]*>`)
)

func TestWhatsNextToggleRenders(t *testing.T) {
	tmpl := whatsNextTemplates(t, "")
	for _, lang := range i18n.SupportedLangs {
		ctx := &web.Context{Lang: lang, CSRF: "tok", Arm: nextstep.ArmTreatment}
		for _, tc := range []struct {
			shown       bool
			show, event string
		}{
			{true, "true", "onboarding-hide"},
			{false, "false", "onboarding-show"},
		} {
			out := execute(t, tmpl, "profile/whats_next", &web.CtxData{Ctx: ctx, Data: &WhatsNextToggle{Shown: tc.shown}})
			for _, want := range []string{
				`action="[` + lang + `]/onboarding/visibility"`,
				`method="post"`,
				`data-async-target="#whats-next-section"`,
				`data-async-push-state="false"`,
				`name="_csrf" value="tok"`,
				`name="show" value="` + tc.show + `"`,
			} {
				if !strings.Contains(out, want) {
					t.Errorf("lang=%s shown=%v: missing %s in:\n%s", lang, tc.shown, want, out)
				}
			}
			if checkedRe.MatchString(out) != tc.shown {
				t.Errorf("lang=%s shown=%v: wrong checked state:\n%s", lang, tc.shown, out)
			}
			// lib/umami.js reads the event off the label and not off the input.
			label := labelRe.FindString(out)
			for _, want := range []string{
				`data-umami-event="` + tc.event + `"`,
				`data-umami-event-arm="treatment"`,
				`data-umami-event-surface="profile"`,
			} {
				if !strings.Contains(label, want) {
					t.Errorf("lang=%s shown=%v: the label lacks %s: %s", lang, tc.shown, want, label)
				}
			}
			for _, key := range []string{"onboarding.whatsNext", "profile.whatsNext"} {
				if strings.Contains(out, key) {
					t.Errorf("lang=%s: %s has no text", lang, key)
				}
			}
		}
	}
	// Between the page and the press the last step was done elsewhere.
	if out := execute(t, tmpl, "profile/whats_next", &web.CtxData{Ctx: &web.Context{}, Data: (*WhatsNextToggle)(nil)}); strings.TrimSpace(out) != "" {
		t.Errorf("no toggle renders %q", out)
	}
}

// The visit's strongest hint (lib/hint.js, hint-visit) would keep the checklist
// off the home page: switching it on forgets that hint, switching it off does not.
func TestWhatsNextToggleOnForgetsTheStrongestHint(t *testing.T) {
	out := execute(t, whatsNextTemplates(t, ""), "profile/whats_next", &web.CtxData{Ctx: &web.Context{}, Data: &WhatsNextToggle{}})
	want := "if (this.checked) try { sessionStorage.removeItem('hint-visit'); } catch (e) {} this.form.requestSubmit();"
	if !strings.Contains(out, want) {
		t.Errorf("missing %s in:\n%s", want, out)
	}
}

// The press draws the section again from the string in data-async-layout, which
// the server runs from the page's root context, not from where the section
// stands in the view: the result must be what the page itself had.
func TestWhatsNextSectionIsDrawnAgainAsItWas(t *testing.T) {
	view, err := os.ReadFile("../../templates/views/profile/get.html")
	if err != nil {
		t.Fatal(err)
	}
	section := regexp.MustCompile(`(?s){{ with \.Data\.WhatsNext }}.*?\n\s*{{ end }}`).FindString(string(view))
	if section == "" {
		t.Fatal("the profile has no section for the toggle")
	}
	attr := func(out, name string) string {
		m := regexp.MustCompile(name + `="([^"]*)"`).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no %s in:\n%s", name, out)
		}
		return html.UnescapeString(m[1])
	}
	page := func(d *WhatsNextToggle) *web.Context {
		return &web.Context{Lang: "ru", CSRF: "tok", Arm: nextstep.ArmTreatment, Data: &Data{WhatsNext: d}}
	}

	root := page(&WhatsNextToggle{Shown: true})
	out := execute(t, whatsNextTemplates(t, section), "page", root)
	if !strings.Contains(out, `id="whats-next-section"`) {
		t.Fatalf("no container:\n%s", out)
	}
	again := execute(t, whatsNextTemplates(t, attr(out, "data-async-layout")), "page", root)
	if !strings.Contains(again, "<form") || !strings.Contains(out, strings.TrimSpace(again)) {
		t.Errorf("drawn again:\n%s\nin the page:\n%s", again, out)
	}
	// The error page answers from a context without Data: the press of a page
	// opened before its reader came into the control arm.
	if out := execute(t, whatsNextTemplates(t, attr(out, "data-async-layout")), "page", &web.Context{Lang: "ru"}); strings.TrimSpace(out) != "" {
		t.Errorf("an error page draws the section as %q", out)
	}
	// The counter in the navbar and the row in the mobile menu follow the toggle.
	if got := attr(out, "data-async-update-nav"); got != `{{ template "nav" . }}` {
		t.Errorf("the navbar is updated from %q", got)
	}
	if out := execute(t, whatsNextTemplates(t, section), "page", page(nil)); strings.TrimSpace(out) != "" {
		t.Errorf("without a toggle the profile has %q", out)
	}
}
