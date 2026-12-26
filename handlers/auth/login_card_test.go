package auth

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/reward"
)

// renderLoginCard renders the real login view, with the real locales, as
// /login?from=<from> shows it in lang.
func renderLoginCard(t *testing.T, from, lang string) string {
	t.Helper()
	return renderLoginCardArm(t, from, lang, "")
}

// renderLoginCardArm is renderLoginCard for a request of next-steps arm ("":
// none in the context).
func renderLoginCardArm(t *testing.T, from, lang, arm string) string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/login?from="+from+"&return-url=%2F0123", nil)
	if arm != "" {
		c.Request = c.Request.WithContext(nextstep.WithAssignment(c.Request.Context(), nextstep.Assignment{Bucket: 3, Arm: arm}))
	}
	_, data := (&Handler{identityManagedExternally: true}).loginView(c)

	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	stub := func(...any) template.HTML { return "" }
	tpl, err := template.New("login").Funcs(template.FuncMap{
		"t":        func(lang, key string) string { return h.T(lang, key) },
		"tpHTML":   stub,
		"langPath": stub,
		"asset":    stub,
		"tnw":      stub,
		// Whether a title may be tried: services/template, TestTheTryOnStremioPages.
		"stremioTitle": func(...any) *reward.Title { return nil },
		"isPaid":       func(any) bool { return true },
	}).ParseFiles("../../templates/views/auth/login.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.New("job/log").Parse(""); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]any{"Lang": lang, "Data": data}); err != nil {
		t.Fatalf("%s: %v", lang, err)
	}
	return buf.String()
}

// A visitor sent to sign in by a resource link (from=resource, the resource
// page under RESOURCE_LINKS_REQUIRE_SIGN_IN) is told why, in their language:
// the real login view, the real locales.
func TestLoginCardForResourceLink(t *testing.T) {
	for lang, want := range map[string]string{
		"en": "Sign in to open this link.",
		"ru": "Войдите, чтобы открыть эту ссылку.",
	} {
		out := renderLoginCard(t, "resource", lang)
		if !strings.Contains(out, want) {
			t.Errorf("%s: the card does not say %q", lang, want)
		}
		if strings.Contains(out, "resource.signInCard") || strings.Contains(out, "auth.login.resourceNote") {
			t.Errorf("%s: a key did not resolve", lang)
		}
	}
}

// A gift link's sign-in (from=gift, /gift/<code>?sign-in=1) has its own card
// without the gift's tier or term: /login has no link code to ask about.
func TestLoginCardForGiftLink(t *testing.T) {
	want := &LoginCard{NoteKey: "auth.login.giftNote", IntroKey: "gift.signInCard.intro"}
	if got := loginCardFor("gift", nextstep.ArmTreatment); !reflect.DeepEqual(got, want) {
		t.Fatalf("loginCardFor(gift) = %+v, want %+v", got, want)
	}
	out := renderLoginCard(t, "gift", "ru")
	if !strings.Contains(out, "Войдите, чтобы получить подарок друга.") {
		t.Error("ru: the card does not say why to sign in")
	}
	// No features, no list: an empty <ul> sagged the card's bottom edge.
	if strings.Contains(out, "<ul") {
		t.Error("ru: an empty feature list in the gift card")
	}
	if out := renderLoginCard(t, "resource", "ru"); !strings.Contains(out, "<ul") {
		t.Error("ru: the resource card lost its feature list")
	}
	if strings.Contains(out, "Silver") || strings.Contains(out, "gift.signInCard") || strings.Contains(out, "auth.login.giftNote") {
		t.Errorf("ru: a tier or an unresolved key in the card")
	}
}

// A magnet link under MAGNET_LINKS_REQUIRE_SIGN_IN (from=magnet) has its own
// card, every key of it written in every language. Its note and intro are its
// own: the resource card speaks of a link someone else added, and a magnet is
// one the visitor followed themselves.
func TestLoginCardForMagnetLink(t *testing.T) {
	card := loginCardFor("magnet", nextstep.ArmTreatment)
	if card == nil {
		t.Fatal("no card for from=magnet")
	}
	if card.NoteKey != "auth.login.magnetNote" || card.IntroKey != "magnet.signInCard.intro" {
		t.Errorf("note %q, intro %q; want the magnet card's own", card.NoteKey, card.IntroKey)
	}
	keys := append([]string{card.NoteKey, card.IntroKey}, card.FeatureKeys...)
	paths, err := filepath.Glob("../../locales/??.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no locales: %v", err)
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var msgs map[string]any
		if err := json.Unmarshal(b, &msgs); err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			if s, _ := msgs[k].(string); s == "" {
				t.Errorf("%s: no %q", filepath.Base(p), k)
			}
		}
	}
}

// /login?from=library no longer says the library needs an account, and the
// Vault card no longer offers points.
func TestLoginCardForLibrarySaysWhatSignInGives(t *testing.T) {
	for lang, c := range map[string]struct{ want, gone, vaultWant, vaultGone string }{
		"en": {"After you sign in, your library is on all your devices.", "Authorization is required to access your library",
			"keep the torrents you need available,", "with points"},
		"ru": {"После входа библиотека будет на всех ваших устройствах.", "Для доступа к библиотеке необходима авторизация",
			"сохранять доступными нужные торренты,", "с помощью очков"},
	} {
		out := renderLoginCard(t, "library", lang)
		if !strings.Contains(out, c.want) || strings.Contains(out, c.gone) {
			t.Errorf("%s library card:\n%s", lang, out)
		}
		// feature3 of loginCardFor("vault"): the new line is there, so the absence below is not vacuous.
		if v := renderLoginCard(t, "vault", lang); !strings.Contains(v, c.vaultWant) || strings.Contains(v, c.vaultGone) {
			t.Errorf("%s: the Vault card:\n%s", lang, v)
		}
	}
}

// The control arm keeps the /login texts it had, the treatment gets the new keys.
func TestLoginCardForControlKeepsTodaysKeys(t *testing.T) {
	for _, c := range []struct{ from, arm, want, gone string }{
		{"library", nextstep.ArmControl, "auth.login.libraryNote", "auth.login.libraryNoteNext"},
		{"library", nextstep.ArmTreatment, "auth.login.libraryNoteNext", "auth.login.libraryNote"},
		{"vault", nextstep.ArmControl, "vault.signInCard.feature3", "vault.signInCard.feature3Next"},
		{"vault", nextstep.ArmTreatment, "vault.signInCard.feature3Next", "vault.signInCard.feature3"},
	} {
		card := loginCardFor(c.from, c.arm)
		keys := append([]string{card.NoteKey}, card.FeatureKeys...)
		if !slices.Contains(keys, c.want) || slices.Contains(keys, c.gone) {
			t.Errorf("%s %s: %v", c.from, c.arm, keys)
		}
	}
	// Through the handler's view, so the arm reaches the card from the request.
	out := renderLoginCardArm(t, "library", "ru", nextstep.ArmControl)
	if !strings.Contains(out, "Для доступа к библиотеке необходима авторизация") ||
		strings.Contains(out, "После входа библиотека будет на всех ваших устройствах.") {
		t.Errorf("control /login?from=library:\n%s", out)
	}
}
