package resource

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/statusview"
	"github.com/webtor-io/web-ui/services/vault"
	w "github.com/webtor-io/web-ui/services/web"
)

// UX audit M2 (owner, 2026-12-13): on a resource other people's pledges
// already keep in Vault, "In Vault" stood next to "Save to Vault", and the
// click -- the viewer's own pledge, the full RequiredVP, frozen for a day --
// read as a no-op or as the way to watch it. The badge now says the
// resource's state ("Stored in Vault"), the modal says what the pledge adds
// before the click, and the three Save to Vault events say whether the
// resource was already stored when the page was rendered.

const storedLineEn = "Already stored in Vault. Your pledge adds it to My Vault and keeps it there even if others remove theirs."

var storedLineRu = template.HTMLEscapeString("Уже хранится в Vault. Ваш вклад добавит его в «Мой Vault» и сохранит, даже если другие уберут свои.")

// The line is true only of a resource stored now, by others' pledges, none
// of them the viewer's: not while it is still being saved (funded, not
// vaulted: "already stored" would be false), not once no pledge holds it
// (vaulted, not funded: "even if others remove theirs" would be), not with
// a pledge of the viewer's (it is in their Vault already).
func TestStoredByOthers(t *testing.T) {
	mine := &vaultModels.Pledge{Funded: false}
	for _, c := range []struct {
		name string
		r    *vaultModels.Resource
		mine *vaultModels.Pledge
		want bool
	}{
		{"stored by others", &vaultModels.Resource{Funded: true, Vaulted: true}, nil, true},
		{"stored, a pledge of mine", &vaultModels.Resource{Funded: true, Vaulted: true}, mine, false},
		{"being saved", &vaultModels.Resource{Funded: true}, nil, false},
		{"stored, no pledge holds it", &vaultModels.Resource{Vaulted: true, Expired: true}, nil, false},
		{"not funded", &vaultModels.Resource{}, nil, false},
		{"no row", nil, nil, false},
	} {
		if got := storedByOthers(c.r, c.mine); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// Before the click: the line, above the Store button, wherever that button
// is, and without it, next to "not enough points" (an upgrade is not needed
// to keep what is already kept); not after the viewer's own pledge, not for a
// resource not stored.
func TestVaultModalSaysStoredByOthers(t *testing.T) {
	stored := func(available *float64) *VaultPledgeAddForm {
		f := addForm(available)
		f.StoredByOthers = true
		return f
	}
	checkModal(t, vaultModal(t), []modalCase{
		{"stored by others", &GetData{VaultPledgeAddForm: stored(f64(250))}, []string{storedLineEn, storeForm}, nil, [2]string{storedLineEn, storeForm}},
		{"stored by others, unlimited points", &GetData{VaultPledgeAddForm: stored(nil)}, []string{storedLineEn, storeForm}, nil, [2]string{storedLineEn, storeForm}},
		{"stored by others, not enough points", &GetData{VaultPledgeAddForm: stored(f64(50))}, []string{storedLineEn}, []string{storeForm}, [2]string{}},
		{"my pledge", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, Vaulted: true, FreezePeriod: freezePeriod, ResourceID: intentHash}},
			[]string{removeAsk}, []string{storedLineEn}, [2]string{}},
		{"not stored", &GetData{VaultPledgeAddForm: addForm(f64(250))}, []string{storeForm}, []string{storedLineEn, "Already stored"}, [2]string{}},
	})
	if out := renderModal(t, vaultModal(t), "ru", &GetData{VaultPledgeAddForm: stored(f64(250))}); !strings.Contains(out, storedLineRu) {
		t.Errorf("ru: no %q:\n%s", storedLineRu, out)
	}
	for _, lang := range allLangs {
		out := renderModal(t, vaultModal(t), lang, &GetData{VaultPledgeAddForm: stored(f64(250))})
		if strings.Contains(out, "vault.storedByOthers") || !strings.Contains(out, "Vault") {
			t.Errorf("%s: the line is not translated:\n%s", lang, out)
		}
	}
}

// The badge of a stored resource is its state, not the viewer's action:
// "Stored in Vault", not "Saved" (the button's word once the viewer's own
// pledge is there) nor the bare "In Vault".
func TestStoredBadgeSaysStored(t *testing.T) {
	loc := i18n.New(os.DirFS("../../locales"))
	env := &viewEnv{lang: "en", loc: loc.Localizer("en"), tier: "free", offers: txOffers{}}
	for _, st := range []*TorrentStatus{{State: "vaulted"}, {State: "vaulted", link: true}} {
		if b := env.build(st, statusview.Viewer{}, statusview.Viewer{}, 0, 0, true, 0).Badge; b.Label != "Stored in Vault" {
			t.Errorf("%+v: badge %q", st, b.Label)
		}
	}
	ru := &viewEnv{lang: "ru", loc: loc.Localizer("ru"), tier: "free", offers: txOffers{}}
	if b := ru.build(&TorrentStatus{State: "vaulted"}, statusview.Viewer{}, statusview.Viewer{}, 0, 0, true, 0).Badge; b.Label != "Хранится в Vault" {
		t.Errorf("ru: badge %q", b.Label)
	}
}

// The page's Vault read is the word: "1" stored or being saved, "0" not, and
// nothing when it was not read (no Vault, or the read failed) -- an unknown
// is not a "0".
func TestVaultStored(t *testing.T) {
	for _, c := range []struct {
		name string
		st   *TorrentStatus
		want string
	}{
		{"vaulted", &TorrentStatus{State: "vaulted", vaultRow: "vaulted"}, "1"},
		{"being saved", &TorrentStatus{State: "vaulting", vaultRow: "vaulting"}, "1"},
		{"not in Vault", &TorrentStatus{State: "idle", vaultRow: "idle"}, "0"},
		// The resource's fact, whatever the viewer is shown (vaultShown).
		{"vaulted, shown as the cache", &TorrentStatus{State: "cached", vaultRow: "vaulted"}, "1"},
		{"being saved, not shown", &TorrentStatus{State: "caching", vaultRow: "vaulting"}, "1"},
		{"not read", &TorrentStatus{State: "idle"}, ""},
		{"no status", nil, ""},
	} {
		if got := (&GetData{TorrentStatus: c.st}).VaultStored(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}

	ctx := context.Background()
	for _, c := range []struct {
		name string
		res  *vaultModels.Resource
		want string
	}{
		{"stored", &vaultModels.Resource{Funded: true, Vaulted: true}, "1"},
		{"stored, no pledge holds it", &vaultModels.Resource{Vaulted: true, Expired: true}, "1"},
		{"being saved", &vaultModels.Resource{Funded: true}, "1"},
		{"not funded", &vaultModels.Resource{}, "0"},
		{"no row", nil, "0"},
	} {
		h := &Handler{statusVault: fakeStatusVault{res: c.res}}
		if got := (&GetData{TorrentStatus: h.prepareInitialStatus(ctx, &auth.User{}, intentHash, nil)}).VaultStored(); got != c.want {
			t.Errorf("read, %s: %q, want %q", c.name, got, c.want)
		}
	}
	tctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	h := &Handler{statusVault: blockingVault{&atomic.Int32{}}}
	if got := (&GetData{TorrentStatus: h.prepareInitialStatus(tctx, &auth.User{}, intentHash, nil)}).VaultStored(); got != "" {
		t.Errorf("the read failed: %q, want none", got)
	}
	if got := (&GetData{TorrentStatus: (&Handler{}).prepareInitialStatus(ctx, &auth.User{}, intentHash, nil)}).VaultStored(); got != "" {
		t.Errorf("no Vault: %q, want none", got)
	}
}

func vaultButtonTpl(t *testing.T) *template.Template {
	t.Helper()
	tpl, err := template.New("button.html").Funcs(intentFuncs(t)).ParseFiles("../../templates/partials/vault/button.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return tpl
}

// eventTag is the opening tag of the element that sends event.
func eventTag(t *testing.T, html, event string) string {
	t.Helper()
	m := regexp.MustCompile(`<(?:a|button)\b[^>]*data-umami-event="` + event + `"[^>]*>`).FindString(html)
	if m == "" {
		t.Fatalf("no %s in:\n%s", event, html)
	}
	return m
}

func storedAttr(tag string) string {
	if m := regexp.MustCompile(`data-umami-event-stored="([^"]*)"`).FindStringSubmatch(tag); m != nil {
		return m[1]
	}
	return "none"
}

// vault-clicked and vault-clicked-anonymous -- the button and the status
// hint's link alike -- and vault-store-confirmed carry `stored` as the
// page's Vault read said it; no property when it was not read.
func TestVaultEventsSayStored(t *testing.T) {
	signedIn := &auth.User{ID: uuid.FromStringOrNil("7c1b5f7e-4f4e-4b43-9d4e-1f9a1b2c3d4e")}
	// "1": a stored resource as a viewer without a pledge has it -- the
	// badge says "Cached" (vaultShown), `stored` the resource's fact.
	statuses := map[string]*TorrentStatus{
		"1":    {State: "cached", vaultRow: "vaulted"},
		"0":    {State: "idle", vaultRow: "idle"},
		"none": {State: "idle"},
	}
	button, status := vaultButtonTpl(t), txTemplates(t)
	var missing *statusview.View
	for _, st := range txStates(t) {
		if st.Design == "missing_idle" {
			missing = st.Status.View
		}
	}
	for want, st := range statuses {
		for event, user := range map[string]*auth.User{"vault-clicked": signedIn, "vault-clicked-anonymous": {}} {
			ctx := &w.Context{Lang: "en", Path: "/" + intentHash, User: user, Vault: true, Data: &GetData{TorrentStatus: st}}
			var b bytes.Buffer
			if err := button.ExecuteTemplate(&b, "vault/button", &w.CtxData{Ctx: ctx, Data: &VaultButton{}}); err != nil {
				t.Fatal(err)
			}
			if got := storedAttr(eventTag(t, b.String(), event)); got != want {
				t.Errorf("button %s, %s: stored %q", event, want, got)
			}
			page := txPage()
			page.User, page.Data.(*GetData).TorrentStatus = user, st
			html := txBlock(txRender(t, status, "resource/status", (&w.Helper{}).WithContext(page, missing)))
			if got := storedAttr(eventTag(t, html, event)); got != want {
				t.Errorf("status link %s, %s: stored %q", event, want, got)
			}
		}
		modal := renderModal(t, vaultModal(t), "en", &GetData{VaultPledgeAddForm: addForm(f64(250)), TorrentStatus: st})
		if got := storedAttr(eventTag(t, modal, "vault-store-confirmed")); got != want {
			t.Errorf("vault-store-confirmed, %s: stored %q", want, got)
		}
	}
}

// Through the page with a real database: the pledge form a signed-in viewer
// opens says the resource is stored by others only for a stored, funded row
// with no pledge of theirs, and the page's `stored` is its Vault read.
func TestPledgeFormSaysStoredByOthers(t *testing.T) {
	db := pgtest.Start(t)
	pgCS := pgtest.CS(t, db)
	o := newUploadPageUser(t, db)
	if _, err := db.Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, NULL)`, o); err != nil {
		t.Fatal(err)
	}
	const gib = 1 << 30
	for n, c := range []struct {
		name                   string
		funded, vaulted, row   bool
		mine                   bool
		storedByOthers, stored string
	}{
		{"stored by others", true, true, true, false, "true", "1"},
		{"stored, a pledge of mine", true, true, true, true, "false", "1"},
		{"being saved", true, false, true, false, "false", "1"},
		{"no row", false, false, false, false, "false", "0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := fmt.Sprintf("%040x", 0x5700+n)
			if c.row {
				if _, err := db.Exec(`INSERT INTO vault.resource (resource_id, required_vp, funded_vp, funded, vaulted, name) VALUES (?, 2, ?, ?, ?, 'n')`,
					id, map[bool]int{true: 2}[c.funded], c.funded, c.vaulted); err != nil {
					t.Fatal(err)
				}
			}
			if c.mine {
				// The viewer's own pledge, unfunded: the Store form is still
				// offered, and the resource is in their Vault already.
				if _, err := db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, false)`, id, o); err != nil {
					t.Fatal(err)
				}
			}
			rest := viewAPI(t, map[string]any{"size": 2 * gib, "files_count": 1, "private": false, "reserved": nil})
			ru, _ := url.Parse(rest.URL)
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			for _, f := range api.RegisterFlags(nil) {
				f.Apply(fs)
			}
			if err := fs.Parse([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
				"--rapidapi-host=", "--rapidapi-key="}); err != nil {
				t.Fatal(err)
			}
			cc := cli.NewContext(cli.NewApp(), fs, nil)
			v := vault.New(cc, &vault.Api{}, claims.New(nil, nil, nil), http.DefaultClient, pgCS, api.New(cc, http.DefaultClient))
			r := newResourceRouterPG(t, rest, v, &models.User{UserID: o}, pgCS)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+id+"?pledge-form=true", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d, body %q", w.Code, w.Body.String())
			}
			if want := "[storedByOthers=" + c.storedByOthers + "][stored=" + c.stored + "]"; !strings.Contains(w.Body.String(), want) {
				t.Errorf("body %q, want %s", w.Body.String(), want)
			}
		})
	}
}
