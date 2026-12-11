package device

import (
	"html/template"
	"os"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	web "github.com/webtor-io/web-ui/services/web"
)

// The device view is a four-state machine and the rare states never render in
// a normal click-through, so each state is rendered standalone here. The
// confirm-state assertions pin two regressions at once: the missing _csrf
// hidden field (the 2026-08-10 "CSRF token mismatch" on /device/confirm) and
// the async-library wiring (data-async-target + the container's layout).
func renderState(t *testing.T, state string) string {
	t.Helper()
	return render(t, state, &auth.User{Email: "viewer@example.com"}, "webtor-cli @ host")
}

func render(t *testing.T, state string, u *auth.User, deviceName string) string {
	t.Helper()
	src, err := os.ReadFile("../../templates/views/device/get.html")
	if err != nil {
		t.Fatal(err)
	}
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tpl := template.New("view").Funcs(template.FuncMap{
		"t":           func(lang, key string) string { return key },
		"tp":          h.Tp,
		"langPath":    func(lang, p string) string { return p },
		"accountName": (&web.Helper{}).AccountName,
	})
	if _, err := tpl.Parse(string(src)); err != nil {
		t.Fatalf("parse: %v", err)
	}
	var sb strings.Builder
	err = tpl.ExecuteTemplate(&sb, "main", map[string]any{
		"Lang": "en",
		"CSRF": "csrf-token-value",
		"User": u,
		"Data": &Data{State: state, Code: "F7KQ-29XD", DeviceName: deviceName},
	})
	if err != nil {
		t.Fatalf("execute state %q: %v", state, err)
	}
	return sb.String()
}

func TestConfirmStateCarriesCSRFAndAsyncTarget(t *testing.T) {
	out := renderState(t, "confirm")
	for _, want := range []string{
		`name="_csrf" value="csrf-token-value"`,
		`name="code" value="F7KQ-29XD"`,
		`data-async-target="#device-card"`,
		`id="device-card"`,
		`data-async-layout`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("confirm state lacks %s", want)
		}
	}
}

func TestAllStatesRender(t *testing.T) {
	for _, state := range []string{"input", "confirm", "done", "invalid"} {
		if out := renderState(t, state); len(out) < 100 {
			t.Errorf("state %q rendered suspiciously little output", state)
		}
	}
}

// The device names itself, so the card labels the name as its claim, and it
// says which account the key is for: a code someone else sent is granted to
// whoever is signed in here.
func TestConfirmStateLabelsTheDeviceNameAndNamesTheAccount(t *testing.T) {
	out := render(t, "confirm", &auth.User{Email: "viewer@example.com"}, "<b>Living room TV</b>")
	for _, want := range []string{
		"Device reports its name as: &lt;b&gt;Living room TV&lt;/b&gt;",
		"Signed in as viewer@example.com — the device will get access to this account.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("confirm state lacks %q:\n%s", want, out)
		}
	}
}

// No email to show (an instance without Postgres, a relay address): the
// account line is left out, not filled with a placeholder.
func TestConfirmStateWithoutAccountNameOmitsTheLine(t *testing.T) {
	for _, u := range []*auth.User{nil, {}, {Email: "x@privaterelay.appleid.com"}} {
		if out := render(t, "confirm", u, ""); strings.Contains(out, "Signed in as") || strings.Contains(out, "Device reports") {
			t.Errorf("user %+v: unexpected line:\n%s", u, out)
		}
	}
}
