package template_test

import (
	"bytes"
	"fmt"
	"html"
	"html/template"
	"os"
	"slices"
	"strings"
	"testing"

	hc "github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/claims/claimstest"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
	"github.com/webtor-io/web-ui/services/web"
)

// stremioPages renders the pages that send a visitor to the Stremio addon: the
// block that ends its tool pages, both instructions and the sign-in it leads a
// guest to. title is what the site says of a title to try; add gets every page
// with its address.
func stremioPages(t *testing.T, langs []string, title *reward.Title, arm string, add func(name, lang, out string)) {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	funcs := template.FuncMap{
		"t": h.T, "tHTML": h.THTML, "tpHTML": h.TpHTML, "tnw": h.Tnw, "langPath": i18n.LangPath,
		"asset":  func(name string) template.HTML { return template.HTML("[asset:" + name + "]") },
		"isPaid": (*web.Helper)(nil).IsPaid,
		// As reward.Helper: the control group is told nothing.
		"stremioTitle": func(_ *auth.User, _ *claims.Data, arm string) *reward.Title {
			if arm == nextstep.ArmControl {
				return nil
			}
			return title
		},
	}
	render := func(file, name string, data any) string {
		tpl, err := template.New("page").Funcs(funcs).ParseFiles("../../templates/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tpl.New("job/log").Parse(""); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, name, data); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		return buf.String()
	}
	for _, lang := range langs {
		page := func() *web.Context {
			return &web.Context{Lang: lang, User: &auth.User{}, Arm: arm, Claims: claimstest.Free()}
		}
		for i := range hc.Tools {
			tool := &hc.Tools[i]
			if slices.ContainsFunc(tool.Sections, func(s hc.AboutSection) bool { return s.CTA == "stremio" }) {
				add("/"+tool.Url, lang, render("partials/stremio_cta.html", "stremio_cta", &web.CtxData{Ctx: page(), Data: tool}))
			}
		}
		for _, name := range []string{"stremio", "stremio_addon"} {
			add("/instructions/"+name, lang, render("views/instructions/"+name+".html", "main", page()))
		}
		c := page()
		c.Data = map[string]any{"Instruction": "stremio-configure"}
		add("/login?from=stremio-configure", lang, render("views/auth/login.html", "main", c))
	}
}

func titleTo(state reward.State, left int) *reward.Title {
	return &reward.Title{Status: &reward.Status{Kind: reward.KindStremio, State: state, Resources: left + 1, Used: 1, Days: 3}}
}

// The control group's pages, and everybody's with no title left to try, byte
// for byte as they were before one could be. The golden is not recorded again.
// Where none is offered at all, the sign-in page adds that a plan is needed.
func TestStremioPagesAreUnchanged(t *testing.T) {
	const golden = "testdata/stremio_pages.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		title *reward.Title
		arm   string
	}{
		{"control", titleTo(reward.StateAvailable, 1), nextstep.ArmControl},
		{"nothing to say", nil, nextstep.ArmTreatment},
		{"running", titleTo(reward.StateActive, 0), nextstep.ArmTreatment},
		{"over", titleTo(reward.StateUsed, 0), nextstep.ArmTreatment},
	} {
		var got strings.Builder
		stremioPages(t, []string{"en", "ru"}, c.title, c.arm, func(name, lang, out string) {
			if c.name == "nothing to say" && strings.HasPrefix(name, "/login") {
				note := `<span class="block mt-1">` + i18n.NewHelper(i18n.New(os.DirFS("../../locales"))).T(lang, "stremio.needsPlan") + `</span>`
				if strings.Count(out, note) != 1 {
					t.Errorf("%s: no word of the plan:\n%s", lang, out)
				}
				out = strings.Replace(out, note, "", 1)
			}
			fmt.Fprintf(&got, "=== %s, %s\n%s", lang, name, out)
		})
		if got.String() != string(want) {
			t.Errorf("%s: changed from %s:\n%s", c.name, golden, got.String())
		}
	}
}

// With a title left to try each of them says so once, how many in words; the
// instructions in place of "a paid plan only".
func TestTheTryOnStremioPages(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	for left, ru := range map[int]string{1: "Попробуйте один\u00a0фильм или серию без подписки", 2: "Попробуйте два\u00a0фильма или серии без подписки"} {
		pages := map[string]int{}
		stremioPages(t, i18n.SupportedLangs, titleTo(reward.StateAvailable, left), nextstep.ArmTreatment, func(name, lang, out string) {
			pages[lang]++
			phrase := h.Tnw(lang, "stremio.try.offer", left)
			if lang == "ru" && phrase != ru {
				t.Fatalf("%d left: %q, want %q", left, phrase, ru)
			}
			out = html.UnescapeString(out)
			if n := strings.Count(out, phrase); n != 1 {
				t.Errorf("%s, %s, %d left: %d times %q", lang, name, left, n, phrase)
			}
			if paid := string(h.THTML(lang, "instructions.paidOnly")); strings.Contains(out, html.UnescapeString(paid)) {
				t.Errorf("%s, %s: a paid plan only, beside a title to try", lang, name)
			}
		})
		for _, lang := range i18n.SupportedLangs {
			if pages[lang] != pages["en"] || pages[lang] < 5 {
				t.Errorf("%s: %d pages", lang, pages[lang])
			}
		}
	}
}
