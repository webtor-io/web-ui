package auth

import (
	"bytes"
	"html/template"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/services/i18n"
)

// A visitor sent to sign in by a resource link (from=resource, the resource
// page under RESOURCE_LINKS_REQUIRE_SIGN_IN) is told why, in their language:
// the real login view, the real locales.
func TestLoginCardForResourceLink(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/login?from=resource&return-url=%2F0123", nil)
	_, data := (&Handler{identityManagedExternally: true}).loginView(c)

	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	stub := func(...any) template.HTML { return "" }
	tpl, err := template.New("login").Funcs(template.FuncMap{
		"t":        func(lang, key string) string { return h.T(lang, key) },
		"tpHTML":   stub,
		"langPath": stub,
		"asset":    stub,
	}).ParseFiles("../../templates/views/auth/login.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.New("job/log").Parse(""); err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{
		"en": "Sign in to open this link.",
		"ru": "Войдите, чтобы открыть эту ссылку.",
	} {
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "main", map[string]any{"Lang": lang, "Data": data}); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		out := buf.String()
		if !strings.Contains(out, want) {
			t.Errorf("%s: the card does not say %q", lang, want)
		}
		if strings.Contains(out, "resource.signInCard") || strings.Contains(out, "auth.login.resourceNote") {
			t.Errorf("%s: a key did not resolve", lang)
		}
	}
}
