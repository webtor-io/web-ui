package template_test

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"slices"
	"strings"
	"testing"

	hc "github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/web"
)

// The pages that send a visitor to the Stremio addon: the block that ends its
// tool pages, both instructions and the sign-in it leads a guest to. The
// control group's, byte for byte as they were before a title could be tried.
// The golden is not recorded again.
func TestStremioPagesAreUnchanged(t *testing.T) {
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	funcs := template.FuncMap{
		"t": h.T, "tHTML": h.THTML, "tpHTML": h.TpHTML, "langPath": i18n.LangPath,
		"asset": func(name string) template.HTML { return template.HTML("[asset:" + name + "]") },
	}
	render := func(b *strings.Builder, file, name string, data any) {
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
		b.Write(buf.Bytes())
	}
	var got strings.Builder
	for _, lang := range []string{"en", "ru"} {
		page := func() *web.Context {
			return &web.Context{Lang: lang, User: &auth.User{}, Arm: nextstep.ArmControl}
		}
		for i := range hc.Tools {
			tool := &hc.Tools[i]
			if slices.ContainsFunc(tool.Sections, func(s hc.AboutSection) bool { return s.CTA == "stremio" }) {
				fmt.Fprintf(&got, "=== %s, /%s\n", lang, tool.Url)
				render(&got, "partials/stremio_cta.html", "stremio_cta", &web.CtxData{Ctx: page(), Data: tool})
			}
		}
		for _, name := range []string{"stremio", "stremio_addon"} {
			fmt.Fprintf(&got, "=== %s, /instructions/%s\n", lang, name)
			render(&got, "views/instructions/"+name+".html", "main", page())
		}
		fmt.Fprintf(&got, "=== %s, /login?from=stremio-configure\n", lang)
		c := page()
		c.Data = map[string]any{"Instruction": "stremio-configure"}
		render(&got, "views/auth/login.html", "main", c)
	}

	const golden = "testdata/stremio_pages.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Errorf("changed from %s:\n%s", golden, got.String())
	}
}
