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

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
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
// read as a no-op or as the way to watch it. The badge says the resource's
// state ("Stored in Vault"), and the three Save to Vault events say whether
// the resource was already stored when the page was rendered. On 2026-12-18
// the owner took back what of that a viewer without a pledge of their own is
// told: the badge says Vault only to the resource's pledgers (vaultShown),
// and the modal's "Already stored in Vault... even if others remove theirs"
// is gone -- it said that someone else stored it.

// The modal says nothing of the resource in Vault to a viewer without a
// pledge of their own on it: the plain form, whoever else keeps it, and the
// form too on the success URL, which anyone can type. Over a pledge of the
// viewer's, funded or not, the saved view as before.
func TestPledgeModalSaysNothingOfOthers(t *testing.T) {
	db := pgtest.Start(t)
	pgCS := pgtest.CS(t, db)
	o, other := newUploadPageUser(t, db), newUploadPageUser(t, db)
	if _, err := db.Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, NULL)`, o); err != nil {
		t.Fatal(err)
	}
	_, v := pledgeVault(t, pgCS, claims.New(nil, nil, nil))
	h := &Handler{vault: v, rewards: openRewards(t, pgCS)}
	tr := intentFuncs(t)["t"].(func(string, string) string)
	stored, saved := tr("en", "vault.alreadyStored"), tr("en", "vault.pledgeSuccess")
	const form, success = "?pledge-form=true", "?from=/vault/add&status=success"
	for n, c := range []struct {
		name                 string
		funded, vaulted, row bool
		// mine: the viewer's own pledge, "" none, else "funded" or
		// "unfunded"; someone else's holds every funded row.
		mine, query string
		has, hasNot []string
	}{
		{"stored by others", true, true, true, "", form, []string{storeForm}, []string{stored, saved, "Already stored"}},
		{"stored by others, the success URL", true, true, true, "", success, []string{storeForm}, []string{stored, saved, "Already stored"}},
		{"being saved by others, the success URL", true, false, true, "", success, []string{storeForm}, []string{stored, saved}},
		{"no row, the success URL", false, false, false, "", success, []string{storeForm}, []string{stored, saved}},
		// Mine was made just now: frozen, the time left in place of Remove.
		{"stored, my pledge", true, true, true, "funded", form, []string{stored, freezeNote}, []string{storeForm, removeAsk}},
		// The saved view is the viewer's own pledge funded, not the row.
		{"stored, my pledge unfunded", true, true, true, "unfunded", form, []string{storeForm}, []string{stored, saved}},
		{"just saved, the success URL", true, false, true, "funded", success, []string{saved}, []string{storeForm}},
		{"my unfunded pledge, the success URL", false, false, true, "unfunded", success, []string{saved}, []string{storeForm}},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := fmt.Sprintf("%040x", 0x5800+n)
			if c.row {
				if _, err := db.Exec(`INSERT INTO vault.resource (resource_id, required_vp, funded_vp, funded, vaulted, name) VALUES (?, 2, ?, ?, ?, 'n')`,
					id, map[bool]int{true: 2}[c.funded], c.funded, c.vaulted); err != nil {
					t.Fatal(err)
				}
			}
			if c.funded {
				if _, err := db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount) VALUES (?, ?, 2)`, id, other); err != nil {
					t.Fatal(err)
				}
			}
			if c.mine != "" {
				if _, err := db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, ?)`, id, o, c.mine == "funded"); err != nil {
					t.Fatal(err)
				}
			}
			gc, _ := gin.CreateTestContext(httptest.NewRecorder())
			gc.Request = httptest.NewRequest(http.MethodGet, "/"+id+c.query, nil)
			f, err := h.prepareVaultPledgeAddForm(gc, &GetArgs{ID: id, User: &auth.User{ID: o}}, false)
			if err != nil {
				t.Fatal(err)
			}
			checkModal(t, vaultModal(t), []modalCase{{c.name, &GetData{VaultPledgeAddForm: f}, c.has, c.hasNot, [2]string{}}})
		})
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

// Signing in from the Vault button, or the status hint's Vault link, comes back
// with the pledge form open; the control group keeps the link to the page alone.
func TestVaultSignInOpensTheForm(t *testing.T) {
	const form = `href="/ru/login?from=vault&amp;return-url=%2Fru%2F` + intentHash + `%3Fpledge-form%3Dtrue"`
	const page = `href="/ru/login?from=vault&return-url=%2fru%2f` + intentHash + `"`
	button, status := vaultButtonTpl(t), txTemplates(t)
	var missing *statusview.View
	for _, st := range txStates(t) {
		if st.Design == "missing_idle" {
			missing = st.Status.View
		}
	}
	for arm, want := range map[string]string{"": form, "treatment": form, "control": page} {
		ctx := &w.Context{Lang: "ru", Path: "/" + intentHash, User: &auth.User{}, Vault: true, Arm: arm, Data: &GetData{}}
		var b bytes.Buffer
		if err := button.ExecuteTemplate(&b, "vault/button", &w.CtxData{Ctx: ctx, Data: &VaultButton{}}); err != nil {
			t.Fatal(err)
		}
		if tag := eventTag(t, b.String(), "vault-clicked-anonymous"); !strings.Contains(tag, want) {
			t.Errorf("button, arm %q: %s", arm, tag)
		}
		hint := txPage()
		hint.Arm = arm
		html := txBlock(txRender(t, status, "resource/status", (&w.Helper{}).WithContext(hint, missing)))
		if tag := eventTag(t, html, "vault-clicked-anonymous"); !strings.Contains(tag, want) {
			t.Errorf("status link, arm %q: %s", arm, tag)
		}
	}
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

// Through the page with a real database: the page's `stored` is its Vault
// read, the resource's fact whoever the viewer; its first status is what
// this viewer is shown (Vault's state to a pledger only); and the success
// URL opens the saved view only over a pledge of the viewer's own.
func TestPledgeFormPageSaysStored(t *testing.T) {
	db := pgtest.Start(t)
	pgCS := pgtest.CS(t, db)
	o := newUploadPageUser(t, db)
	if _, err := db.Exec(`INSERT INTO vault.user_vp (user_id, total) VALUES (?, NULL)`, o); err != nil {
		t.Fatal(err)
	}
	for n, c := range []struct {
		name                 string
		funded, vaulted, row bool
		mine                 bool
		status, stored       string
		// state: the page's first status, as this viewer is shown it
		// (prepareInitialStatus with the page's user).
		state string
	}{
		{"stored by others", true, true, true, false, "", "1", "idle"},
		{"stored, a pledge of mine", true, true, true, true, "success", "1", "vaulted"},
		{"being saved", true, false, true, false, "", "1", "idle"},
		{"no row", false, false, false, false, "", "0", "idle"},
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
				// The viewer's own pledge, unfunded: a pledge row all the
				// same.
				if _, err := db.Exec(`INSERT INTO vault.pledge (resource_id, user_id, amount, funded) VALUES (?, ?, 2, false)`, id, o); err != nil {
					t.Fatal(err)
				}
			}
			rest, v := pledgeVault(t, pgCS, claims.New(nil, nil, nil))
			r := newResourceRouterPG(t, rest, v, &models.User{UserID: o}, pgCS)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+id+"?from=/vault/add&status=success", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status %d, body %q", w.Code, w.Body.String())
			}
			if want := "[pledgeStatus=" + c.status + "][stored=" + c.stored + "][state=" + c.state + "]"; !strings.Contains(w.Body.String(), want) {
				t.Errorf("body %q, want %s", w.Body.String(), want)
			}
		})
	}
}

// pledgeVault is a Vault on pg whose rest-api (rest) has every resource at
// 2 GiB, one file: a pledge's 2 VP, frozen for Vault's default period.
func pledgeVault(t *testing.T, pg *cs.PG, cl *claims.Claims) (*httptest.Server, *vault.Vault) {
	t.Helper()
	rest := viewAPI(t, map[string]any{"size": 2 << 30, "files_count": 1, "private": false, "reserved": nil})
	ru, _ := url.Parse(rest.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range vault.RegisterFlags(api.RegisterFlags(nil)) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--rapidapi-host=", "--rapidapi-key="}); err != nil {
		t.Fatal(err)
	}
	cc := cli.NewContext(cli.NewApp(), fs, nil)
	return rest, vault.New(cc, &vault.Api{}, cl, http.DefaultClient, pg, api.New(cc, http.DefaultClient))
}
