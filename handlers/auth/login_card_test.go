package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/web"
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
	return renderLoginCardWith(t, &Handler{identityManagedExternally: true}, "", from, lang, arm)
}

// loginContext is GET /login?from=<from> of session sid ("": no session in the
// context) in next-steps arm ("": none).
func loginContext(sid, from, arm string) *gin.Context {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/login?from="+from+"&return-url=%2F0123", nil)
	if arm != "" {
		c.Request = c.Request.WithContext(nextstep.WithAssignment(c.Request.Context(), nextstep.Assignment{Bucket: 3, Arm: arm}))
	}
	if sid != "" {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), session.Session{}, &session.Session{ID: sid}))
	}
	return c
}

// renderLoginCardWith is renderLoginCardArm through a given handler and session.
func renderLoginCardWith(t *testing.T, handler *Handler, sid, from, lang, arm string) string {
	t.Helper()
	_, data := handler.loginView(loginContext(sid, from, arm))

	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	stub := func(...any) template.HTML { return "" }
	tpl, err := template.New("login").Funcs(template.FuncMap{
		"t":        func(lang, key string) string { return h.T(lang, key) },
		"tn":       h.Tn,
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

// guestLibraries is a Redis where session "sid" saved 21 torrents and "sid3" 3.
func guestLibraries(t *testing.T) (*miniredis.Miniredis, redis.UniversalClient) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	g := guestlib.NewForTest(rdb, true)
	for sid, n := range map[string]int{"sid": 21, "sid3": 3} {
		for i := range n {
			if _, err := g.Add(context.Background(), sid, fmt.Sprintf("%040x", i)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return mr, rdb
}

// /login?from=library says how many saved torrents signing in moves, whatever
// the flag and the arm: the count is a read. The handler's store takes no
// writes, as after the flag is turned off.
func TestLoginCardForLibraryCountsWhatMoves(t *testing.T) {
	_, rdb := guestLibraries(t)
	h := &Handler{identityManagedExternally: true, guest: guestlib.NewForTest(rdb, false)}
	for _, c := range []struct {
		name                 string
		h                    *Handler
		sid, from, lang, arm string
		want, gone           string
	}{
		{"treatment", h, "sid", "library", "ru", nextstep.ArmTreatment, "21 торрент переедет в аккаунт", ""},
		{"control", h, "sid3", "library", "en", nextstep.ArmControl, "3 torrents will move to your account", ""},
		{"another from", h, "sid", "vault", "ru", nextstep.ArmTreatment, "", "переедет в аккаунт"},
		{"nothing saved", h, "none", "library", "ru", nextstep.ArmTreatment, "", "переед"},
		{"no session id", h, "", "library", "ru", nextstep.ArmTreatment, "", "переед"},
		{"no store", &Handler{identityManagedExternally: true}, "sid", "library", "ru", nextstep.ArmTreatment, "", "переед"},
	} {
		out := renderLoginCardWith(t, c.h, c.sid, c.from, c.lang, c.arm)
		if c.want != "" && !strings.Contains(out, c.want) {
			t.Errorf("%s: no %q:\n%s", c.name, c.want, out)
		}
		if c.gone != "" && strings.Contains(out, c.gone) {
			t.Errorf("%s: %q in the card", c.name, c.gone)
		}
		if strings.Contains(out, "guestLibrary.signInMoves") {
			t.Errorf("%s: the key did not resolve", c.name)
		}
	}
}

// /login stands before the guest library middleware and the page's navbar is
// drawn anew from its answer (X-Update-Nav), so the handler counts for the nav
// too: without it the guest's library link would disappear on the way to sign
// in.
func TestLoginNavKeepsTheGuestLibrary(t *testing.T) {
	_, rdb := guestLibraries(t)
	h := &Handler{identityManagedExternally: true, guest: guestlib.NewForTest(rdb, false)}
	c := loginContext("sid3", "nav", "")
	h.loginView(c)

	tr := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	stub := func(...any) string { return "" }
	tpl, err := template.New("nav.html").Funcs(template.FuncMap{
		"t":             func(lang, key string) string { return tr.T(lang, key) },
		"tp":            stub,
		"langPath":      func(_, p string) string { return p },
		"hasAuth":       func(u *auth.User) bool { return u.HasAuth() },
		"langs":         func(...any) []any { return nil },
		"linksEnabled":  func() bool { return false },
		"platformSites": func() bool { return false },
		"has":           func(...any) bool { return false },
		"tierName":      stub,
		"tierSource":    stub,
		"profileName":   stub,
		"blogLang":      stub,
		"signInURL":     stub,
		"asset":         stub,
	}).ParseFiles("../../templates/partials/nav.html")
	if err != nil {
		t.Fatal(err)
	}
	ctx := web.NewContext(c)
	ctx.Lang, ctx.Data = "en", LoginData{}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "nav", ctx); err != nil {
		t.Fatal(err)
	}
	var links []string
	for _, a := range regexp.MustCompile(`(?s)<a [^>]*href="/lib/"[^>]*>.*?</a>`).FindAllString(buf.String(), -1) {
		links = append(links, strings.Join(strings.Fields(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(a, " ")), " "))
	}
	if want := []string{"Library 3", "Library 3"}; !slices.Equal(links, want) {
		t.Errorf("library links %q, want %q", links, want)
	}
}

// The sign-in pages never merge: their navbar reloads itself before the return
// to the page, which is what has to draw the strip.
func TestLoginLeavesTheGuestKeysToTheMerge(t *testing.T) {
	mr, rdb := guestLibraries(t)
	before := mr.Dump()
	h := &Handler{identityManagedExternally: true, guest: guestlib.NewForTest(rdb, true)}
	c := loginContext("sid3", "library", "")
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: uuid.NewV4()}))
	sessions.Sessions("session", cookie.NewStore([]byte("test secret")))(c)
	h.login(c)
	// The count is a guest's: a signed-in visitor's torrents are not moving.
	if _, data := h.loginView(c); data.(LoginData).GuestCount != 0 {
		t.Errorf("signed in: %d torrents to move, want none", data.(LoginData).GuestCount)
	}
	if after := mr.Dump(); after != before {
		t.Errorf("Redis changed:\n%s\nwas:\n%s", after, before)
	}
}
