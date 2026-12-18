package resource

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	uuid "github.com/satori/go.uuid"

	"github.com/webtor-io/web-ui/models"
	vaultModels "github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/statusview"
	vault "github.com/webtor-io/web-ui/services/vault"
)

// Vault's states on the transfer status are shown only to a viewer with a
// pledge of their own on the resource (vaultShown, owner 2026-12-18). Anyone
// else is shown a stored copy as the file whole in our cache, and nothing of
// a transfer under way, queued or failed.

// pledgerID is the signed-in viewer of these tests: the resource's pledger
// where the fake has a pledge for them, a viewer without one where not.
var pledgerID = uuid.FromStringOrNil("3f0c6a52-8a9e-4f0e-9d0b-2a7d1c4e5b61")

var pledger = &auth.User{ID: pledgerID}

// asViewer signs the status stream's request in as pledgerID.
func asViewer(c *gin.Context) {
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), auth.UserContext{}, &models.User{UserID: pledgerID}))
}

// saysVault: the serialized status names Vault anywhere -- a state, a tone,
// a node's kind, a key, a word.
func saysVault(b []byte) bool { return strings.Contains(strings.ToLower(string(b)), "vault") }

func TestVaultShown(t *testing.T) {
	stored := &vaultModels.Resource{Funded: true, Vaulted: true}
	funded := &vaultModels.Resource{Funded: true}
	for _, c := range []struct {
		name string
		db   *vaultModels.Resource
		api  *vault.Resource
		kept bool
	}{
		{"no row", nil, nil, false},
		{"unfunded", &vaultModels.Resource{}, nil, false},
		{"queued", funded, &vault.Resource{Status: vault.StatusQueued}, false},
		{"saving", funded, &vault.Resource{Status: vault.StatusProcessing, StoredSize: 64, TotalSize: 100}, false},
		{"failed", funded, &vault.Resource{Status: vault.StatusFailed}, false},
		{"the transfer done, the row not yet", funded, &vault.Resource{Status: vault.StatusCompleted}, true},
		{"stored", stored, nil, true},
		{"stored, no pledge holds it", &vaultModels.Resource{Vaulted: true, Expired: true}, nil, true},
	} {
		if db, a, kept := vaultShown(c.db, c.api, true); db != c.db || a != c.api || kept {
			t.Errorf("%s, the pledger: %+v %+v kept %v, want Vault's word as it is", c.name, db, a, kept)
		}
		if db, a, kept := vaultShown(c.db, c.api, false); db != nil || a != nil || kept != c.kept {
			t.Errorf("%s, anyone else: %+v %+v kept %v, want no Vault, kept %v", c.name, db, a, kept, c.kept)
		}
	}
}

// The viewer's pledge is read for a signed-in viewer of a resource with a
// row, and again only when the row's funded_vp moved or the row came back;
// a read that fails keeps the last answer and is tried again at the next.
func TestOwnPledge(t *testing.T) {
	ctx := context.Background()
	mine := &vaultModels.Pledge{}
	row := func(vp float64) *vaultModels.Resource {
		return &vaultModels.Resource{Funded: true, Vaulted: true, FundedVP: vp}
	}
	var own ownPledge
	v := &liveVault{}
	step := func(name string, user *auth.User, r *vaultModels.Resource, reads int32, want bool) {
		t.Helper()
		from := v.pledges.Load()
		own.read(ctx, v, user, r)
		if n := v.pledges.Load() - from; n != reads || own.mine != want {
			t.Errorf("%s: %d reads, mine %v; want %d, %v", name, n, own.mine, reads, want)
		}
	}
	step("anonymous", &auth.User{}, row(10), 0, false)
	step("no viewer", nil, row(10), 0, false)
	step("no row", pledger, nil, 0, false)
	v.fail.Store(1)
	v.pledge.Store(mine)
	step("the first read fails: not mine", pledger, row(10), 1, false)
	step("tried again at the next", pledger, row(10), 1, true)
	step("funded_vp the same", pledger, row(10), 0, true)
	step("funded_vp the same again", pledger, row(10), 0, true)
	v.fail.Store(1)
	step("funded_vp moved, the read fails: the last answer", pledger, row(20), 1, true)
	v.pledge.Store(nil)
	step("tried again: the pledge is gone", pledger, row(20), 1, false)
	step("the row gone", pledger, nil, 0, false)
	v.pledge.Store(mine)
	step("the row back, funded_vp as before", pledger, row(20), 1, true)
}

// liveVault is Vault for a stream the test changes under it: the row, the
// viewer's pledge, how many pledge reads fail next; pledges counts them.
type liveVault struct {
	row     atomic.Pointer[vaultModels.Resource]
	pledge  atomic.Pointer[vaultModels.Pledge]
	fail    atomic.Int32
	pledges atomic.Int32
}

func (v *liveVault) GetResource(context.Context, string) (*vaultModels.Resource, error) {
	return v.row.Load(), nil
}

func (v *liveVault) GetVaultAPIResource(context.Context, string) (*vault.Resource, error) {
	return nil, nil
}

func (v *liveVault) GetPledge(context.Context, *auth.User, *vaultModels.Resource) (*vaultModels.Pledge, error) {
	v.pledges.Add(1)
	if v.fail.Load() > 0 {
		v.fail.Add(-1)
		return nil, errors.New("pool exhausted")
	}
	return v.pledge.Load(), nil
}

// shownCase is one resource as the status loop sees it: a stats watch with
// its frames, Vault's row and transfer, and the key the pledger's view has.
type shownCase struct {
	name string
	w    func(t *testing.T) (*statsWatch, time.Time)
	db   *vaultModels.Resource
	api  *vault.Resource
	key  string
	// stored: anyone else is shown the file whole in the cache; else what
	// nobody's pledge would show.
	stored bool
}

// watchWith is a watch of rid whose connect answers conn, fed frames a second
// apart; at is a second after the last.
func watchWith(t *testing.T, rid string, conn statsConn, frames ...api.EventData) (*statsWatch, time.Time) {
	t.Helper()
	w := newStatsWatch(rid, func(context.Context) statsConn { return conn }, (&fakeClock{}).after)
	w.dial(context.Background())
	t0 := time.Now()
	w.result(context.Background(), recvStats(t, w), t0)
	for i, f := range frames {
		w.frame(f, t0.Add(time.Duration(i)*time.Second))
	}
	return w, t0.Add(time.Duration(len(frames)) * time.Second)
}

func shownCases() []shownCase {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	stored := &vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at}
	funded := &vaultModels.Resource{Funded: true}
	open := statsConn{ch: make(chan api.EventData), msg: "connected"}
	// The torrent partly in the cache, 3 seeders: the seeder's word.
	partly := func(t *testing.T) (*statsWatch, time.Time) { return watchWith(t, ssHash, open, statsEvent(40, 3, 5)) }
	// Live and empty for longer than noSeedersAfter, nothing cached.
	empty := func(t *testing.T) (*statsWatch, time.Time) {
		frames := make([]api.EventData, int(noSeedersAfter/time.Second)+2)
		for i := range frames {
			frames[i] = statsEvent(0, 0, 0)
		}
		return watchWith(t, ssHash, open, frames...)
	}
	file := &api.ResourceLink{Kind: "direct", Host: "files.example.org"}
	clip := &api.ResourceLink{Kind: api.LinkKindClip, Host: "posts.example.org"}
	// A copy stored when the stream opened: link-seeder's stats are not
	// opened (linkCopyStored).
	copyAtOpen := func(rl *api.ResourceLink) func(t *testing.T) (*statsWatch, time.Time) {
		return func(t *testing.T) (*statsWatch, time.Time) {
			return watchWith(t, linkPageID, statsConn{msg: "link copy in Vault", link: rl})
		}
	}
	// A stream opened before the copy: link-seeder's frames read the source.
	reading := func(state string) func(t *testing.T) (*statsWatch, time.Time) {
		return func(t *testing.T) (*statsWatch, time.Time) {
			return watchWith(t, linkPageID, statsConn{ch: make(chan api.EventData), msg: "connected", link: file}, linkFrame(43, state, 0))
		}
	}
	return []shownCase{
		{"vaulted torrent", partly, stored, nil, statusview.KeyVaultedIdle, true},
		{"vaulted torrent, the transfer just done", partly, funded, &vault.Resource{Status: vault.StatusCompleted}, statusview.KeyVaultedIdle, true},
		{"vaulting torrent", partly, funded, &vault.Resource{Status: vault.StatusProcessing, StoredSize: 64, TotalSize: 100}, statusview.KeyVaultingIdle, false},
		{"vault_failed", partly, funded, &vault.Resource{Status: vault.StatusFailed, StoredSize: 37, TotalSize: 100}, statusview.KeyVaultFailed, false},
		{"vault_waiting", empty, funded, nil, statusview.KeyVaultWait, false},
		{"link, copy stored", copyAtOpen(file), stored, nil, statusview.KeyLinkCopied, true},
		{"clip without a strong ETag, copy stored", copyAtOpen(clip), stored, nil, statusview.KeyLinkCopied, true},
		{"link, copy stored, the source gone", reading("gone"), stored, nil, statusview.KeyLinkCopied, true},
		{"link, copy being made", reading("ok"), funded, &vault.Resource{Status: vault.StatusProcessing, StoredSize: 40, TotalSize: 100}, statusview.KeyLinkCopying, false},
	}
}

// sentAs is st as one of the stream's flavours sends it: the page's
// (withView, the viewer's reading) or the Vault dashboard's (the badge).
// endless: the message must not end the stream (endsStream).
func sentAs(t *testing.T, st *TorrentStatus, withView bool, viewer statusview.Viewer, now time.Time, endless bool) (map[string]any, []byte) {
	t.Helper()
	env := &viewEnv{lang: "en", loc: i18n.New(os.DirFS("../../locales")).Localizer("en"), tier: "free", offers: txOffers{}, withView: withView}
	env.present(st, viewer, statusview.Viewer{}, 1<<30, 0, now)
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if endless && endsStream(st, env) {
		t.Errorf("withView %v: the stream ends on %s", withView, st.State)
	}
	return m, b
}

// What the status loop sends each viewer (statsWatch.shown, then present):
// the pledger exactly what the status said before the rule; anyone else
// never a word of Vault -- a stored copy as the cache, whole, on the page and
// on the dashboard's stream alike, a transfer as if nobody had pledged.
func TestStatsWatchShown(t *testing.T) {
	reading := statusview.Viewer{Known: true, Present: true, Mbps: 9, CapMbps: 5}
	for _, c := range shownCases() {
		t.Run(c.name, func(t *testing.T) {
			w, now := c.w(t)
			for _, withView := range []bool{true, false} {
				for _, viewer := range []statusview.Viewer{{}, reading} {
					if !withView && viewer.Known {
						continue // the dashboard draws no viewer
					}
					// The pledger: as before the rule, Vault's states.
					mine, mineB := sentAs(t, w.shown(c.db, c.api, true, now), withView, viewer, now, false)
					_, before := sentAs(t, w.status(c.db, c.api, now), withView, viewer, now, false)
					if string(mineB) != string(before) {
						t.Errorf("withView %v, viewer %v: the pledger's status changed\n got %s\nwant %s", withView, viewer.Known, mineB, before)
					}
					if withView && !viewer.Known && get(mine, "view", "key") != c.key {
						t.Errorf("the pledger's key %v, want %s", get(mine, "view", "key"), c.key)
					}
					// Anyone else.
					others, othersB := sentAs(t, w.shown(c.db, c.api, false, now), withView, viewer, now, true)
					if saysVault(othersB) {
						t.Errorf("withView %v, viewer %v: Vault shown to a viewer without a pledge: %s", withView, viewer.Known, othersB)
					}
					if !c.stored {
						_, nobody := sentAs(t, w.shown(nil, nil, false, now), withView, viewer, now, true)
						if string(othersB) != string(nobody) {
							t.Errorf("withView %v, viewer %v: not what nobody's pledge shows\n got %s\nwant %s", withView, viewer.Known, othersB, nobody)
						}
						continue
					}
					if others["state"] != "cached" || others["progress"] != 100.0 {
						t.Errorf("stored: %v %v, want cached 100", others["state"], others["progress"])
					}
					badge := get(others, "badge")
					if withView {
						badge = get(others, "view", "badge")
					}
					if get(badge, "label") != "Cached" || get(badge, "tone") != "ok" || get(badge, "icon") != "check" || get(badge, "info") != nil {
						t.Errorf("stored: badge %v, want the cache's check", badge)
					}
					if !withView {
						continue
					}
					key, src := get(others, "view", "key"), get(others, "view", "nodes", 1)
					if want := map[bool]string{false: statusview.KeyCached, true: statusview.KeyCachedFlow}[viewer.Known]; key != want {
						t.Errorf("stored, viewer %v: key %v, want %s", viewer.Known, key, want)
					}
					// The cache node, whole -- a clip without a strong ETag
					// too: the viewer reads the copy, not the source.
					if get(src, "show") != true || get(src, "kind") != "cache" || get(src, "icon") != "check" {
						t.Errorf("stored, viewer %v: the source node %v, want the cache's check", viewer.Known, src)
					}
					row := get(others, "view", "details", "rows", 1)
					if get(row, "show") != true || get(row, "value") != "100%" || get(row, "sub") != "what we have downloaded so far" {
						t.Errorf("stored: details row %v, want the cache's 100%%", row)
					}
					if get(others, "view", "nodes", 0, "show") != false {
						t.Errorf("stored: the swarm or the source on the chain: %v", get(others, "view", "nodes", 0))
					}
				}
			}
		})
	}
}

// The plan box of a copy shown as the cache says "whole" and sells "N×
// faster", the cached torrent's box -- a link's whose source is gone too.
func TestStatsWatchShown_PlanBoxIsTheCachedOne(t *testing.T) {
	atCap := statusview.Viewer{Known: true, Present: true, Mbps: 5, Limited: true, PlanBox: true, CapMbps: 5}
	for _, c := range shownCases() {
		if !c.stored {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			w, now := c.w(t)
			m, b := sentAs(t, w.shown(c.db, c.api, false, now), true, atCap, now, true)
			sub, _ := get(m, "view", "plan", "download", "box", "sub").(string)
			if get(m, "view", "key") != statusview.KeyCachedTier || !strings.HasPrefix(sub, "The whole file is already with us.") || saysVault(b) {
				t.Errorf("%v %q", get(m, "view", "key"), sub)
			}
		})
	}
}

// The page's first render, before its stream: the same rule (vaultShown),
// the viewer's pledge read once and only for a signed-in viewer of a
// resource with a row. Umami's `stored` stays the resource's fact.
func TestPrepareInitialStatus_ShownToPledgersOnly(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	stored := &vaultModels.Resource{Funded: true, Vaulted: true, VaultedAt: &at, FundedVP: 10}
	funded := &vaultModels.Resource{Funded: true, FundedVP: 10}
	file := &api.ResourceLink{Kind: "direct", Host: "files.example.org"}
	clip := &api.ResourceLink{Kind: api.LinkKindClip, Host: "posts.example.org"}
	env := &viewEnv{lang: "en", loc: i18n.New(os.DirFS("../../locales")).Localizer("en"), tier: "free", offers: txOffers{}}
	ctx := context.Background()
	for _, c := range []struct {
		name         string
		rid          string
		link         *api.ResourceLink
		row          *vaultModels.Resource
		mine, others string
	}{
		{"vaulted torrent", ssHash, nil, stored, statusview.KeyVaultedIdle, statusview.KeyCached},
		{"vaulting torrent", ssHash, nil, funded, statusview.KeyVaultingIdle, statusview.KeyChecking},
		{"link, copy stored", linkPageID, file, stored, statusview.KeyLinkCopied, statusview.KeyCached},
		{"clip without a strong ETag, copy stored", linkPageID, clip, stored, statusview.KeyLinkCopied, statusview.KeyCached},
		{"link, copy being made", linkPageID, file, funded, statusview.KeyLinkCopying, statusview.KeyChecking},
	} {
		for _, v := range []struct {
			name   string
			user   *auth.User
			pledge *vaultModels.Pledge
			reads  int32
			mine   bool
		}{
			{"pledger", pledger, &vaultModels.Pledge{}, 1, true},
			{"signed in, no pledge", pledger, nil, 1, false},
			// The fake would answer a pledge: an anonymous viewer is never
			// asked about.
			{"anonymous", &auth.User{}, &vaultModels.Pledge{}, 0, false},
		} {
			pledges := &atomic.Int32{}
			h := &Handler{statusVault: fakeStatusVault{res: c.row, pledge: v.pledge, pledges: pledges}}
			st := h.prepareInitialStatus(ctx, v.user, c.rid, c.link)
			view := env.build(st, statusview.Viewer{}, statusview.Viewer{}, 0, 0, true, 0)
			want := c.others
			if v.mine {
				want = c.mine
			}
			if view.Key != want || pledges.Load() != v.reads {
				t.Errorf("%s, %s: %s, %d pledge reads; want %s, %d", c.name, v.name, view.Key, pledges.Load(), want, v.reads)
			}
			if got := (&GetData{TorrentStatus: st}).VaultStored(); got != "1" {
				t.Errorf("%s, %s: Umami's stored %q, want the resource's 1", c.name, v.name, got)
			}
			if v.mine {
				continue
			}
			b, _ := json.Marshal(view)
			if saysVault(b) || st.vaultedAt != nil || st.viewTorrent(true).VaultedOn != "" {
				t.Errorf("%s, %s: Vault shown to a viewer without a pledge: %s", c.name, v.name, b)
			}
			// The copy, not the source: the cache drawn for a clip too.
			if want == statusview.KeyCached && (!view.Nodes[1].Show || view.Nodes[1].Icon != "check" || view.Badge.Label != "Cached") {
				t.Errorf("%s, %s: %+v %+v", c.name, v.name, view.Nodes[1], view.Badge)
			}
		}
	}
	// No row: nothing to ask the viewer's pledge about.
	pledges := &atomic.Int32{}
	h := &Handler{statusVault: fakeStatusVault{pledges: pledges}}
	if st := h.prepareInitialStatus(ctx, pledger, ssHash, nil); st.State != "idle" || pledges.Load() != 0 {
		t.Errorf("no row: %s, %d pledge reads", st.State, pledges.Load())
	}
	// A pledge read that fails shows no Vault; the row is still read.
	h = &Handler{statusVault: fakeStatusVault{res: stored, pledge: &vaultModels.Pledge{}, pledgeErr: errors.New("pool exhausted")}}
	st := h.prepareInitialStatus(ctx, pledger, ssHash, nil)
	if st.State != "cached" || (&GetData{TorrentStatus: st}).VaultStored() != "1" {
		t.Errorf("the pledge read failed: %s, stored %q; want cached, 1", st.State, (&GetData{TorrentStatus: st}).VaultStored())
	}
}

// The stream end to end, a torrent Vault stores, the viewer's own link
// unavailable (thp answers 400): the pledger's stream says "vaulted" and
// ends; a viewer without a pledge, signed in or not, is shown the cache, and
// their stream -- the page's and the dashboard's -- never ends, as no cached
// torrent's does.
func TestStatusStream_VaultShownToItsPledgersOnly(t *testing.T) {
	for _, c := range []struct {
		name   string
		mw     []gin.HandlerFunc
		pledge *vaultModels.Pledge
		reads  int32
		mine   bool
	}{
		{"pledger", []gin.HandlerFunc{asViewer}, &vaultModels.Pledge{}, 1, true},
		{"signed in, no pledge", []gin.HandlerFunc{asViewer}, nil, 1, false},
		{"anonymous", nil, &vaultModels.Pledge{}, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			node := newFakeNode(t, nil, func(n *fakeNode) { n.sessStatus = 400 })
			pledges := &atomic.Int32{}
			v := fakeStatusVault{res: &vaultModels.Resource{Funded: true, Vaulted: true, FundedVP: 10}, pledge: c.pledge, pledges: pledges}
			h := &Handler{api: testAPI(t, node.srv), offers: liveOffers(), statusVault: v}
			srv := statusServer(t, h, "free", "5M", c.mw...)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			for _, q := range []string{"&session=1", ""} {
				msgs, raw, rawMu := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok"+q)
				first := until(t, msgs, 5*time.Second, "the first status", func(map[string]any) bool { return true })
				if c.mine {
					if first["state"] != "vaulted" {
						t.Errorf("%q: %v, want vaulted", q, first["state"])
					}
					if q != "" {
						until(t, msgs, 5*time.Second, "the final message", func(m map[string]any) bool { return m["final"] == true })
					}
					select {
					case _, open := <-msgs:
						if open {
							t.Errorf("%q: a message after the last", q)
						}
					case <-time.After(3 * time.Second):
						t.Errorf("%q: the pledger's stream did not end", q)
					}
					continue
				}
				if first["state"] != "cached" || first["progress"] != 100.0 {
					t.Errorf("%q: %v %v, want cached 100", q, first["state"], first["progress"])
				}
				if q != "" && (get(first, "view", "key") != statusview.KeyCached || get(first, "view", "badge", "label") != "Cached") {
					t.Errorf("view %v %v", get(first, "view", "key"), get(first, "view", "badge", "label"))
				}
				if q == "" && get(first, "badge", "label") != "Cached" {
					t.Errorf("the dashboard's badge %v", first["badge"])
				}
				deadline := time.After(3 * time.Second)
				for waiting := true; waiting; {
					select {
					case m, open := <-msgs:
						if !open {
							t.Fatalf("%q: the stream ended", q)
						}
						if m["final"] != nil {
							t.Errorf("%q: final %v", q, m)
						}
					case <-deadline:
						waiting = false
					}
				}
				rawMu.Lock()
				if saysVault([]byte(raw.String())) {
					t.Errorf("%q: Vault on the wire: %s", q, raw.String())
				}
				rawMu.Unlock()
			}
			// Read at each stream's open; never again, the row unchanged.
			if n := pledges.Load(); n != 2*c.reads {
				t.Errorf("%d pledge reads for two streams, want %d", n, 2*c.reads)
			}
		})
	}
}

// A signed-in viewer without a pledge on a stored torrent is shown the
// cache; their pledge -- the row's funded_vp moves -- turns it into Vault's
// "vaulted" on the stream they have open, at the next Vault read (every 2 s
// for them, vaultPollTicks). The pledge is read again only then, not on
// every read.
func TestStatusStream_PledgeReadWhenFundedVPMoves(t *testing.T) {
	t.Parallel()
	node := newFakeNode(t, nil)
	v := &liveVault{}
	v.row.Store(&vaultModels.Resource{Funded: true, Vaulted: true, FundedVP: 10})
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers(), statusVault: v}
	srv := statusServer(t, h, "free", "5M", asViewer)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	until(t, msgs, 5*time.Second, "the cache", func(m map[string]any) bool { return m["state"] == "cached" })
	time.Sleep(2*vaultPollEvery*time.Second + 500*time.Millisecond)
	if n := v.pledges.Load(); n != 1 {
		t.Errorf("%d pledge reads with the row unchanged, want the one at the open", n)
	}
	v.pledge.Store(&vaultModels.Pledge{})
	v.row.Store(&vaultModels.Resource{Funded: true, Vaulted: true, FundedVP: 20})
	until(t, msgs, 2*vaultPollEvery*time.Second+time.Second, "vaulted", func(m map[string]any) bool { return m["state"] == "vaulted" })
	if n := v.pledges.Load(); n != 2 {
		t.Errorf("%d pledge reads, want 2: the open and the move", n)
	}
}

// A pledge read that fails at the stream's open shows the pledger the cache
// -- never Vault to someone it is not -- and is tried again at the next
// Vault read.
func TestStatusStream_PledgeReadFailsShowsNoVault(t *testing.T) {
	t.Parallel()
	node := newFakeNode(t, nil)
	v := &liveVault{}
	v.row.Store(&vaultModels.Resource{Funded: true, Vaulted: true, FundedVP: 10})
	v.pledge.Store(&vaultModels.Pledge{})
	v.fail.Store(1)
	h := &Handler{api: testAPI(t, node.srv), offers: liveOffers(), statusVault: v}
	srv := statusServer(t, h, "free", "5M", asViewer)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	msgs, _, _ := sseStream(ctx, t, srv.URL+"/"+ssHash+"/status?_csrf=tok&session=1")
	first := until(t, msgs, 5*time.Second, "the first status", func(map[string]any) bool { return true })
	if first["state"] != "cached" {
		t.Errorf("the pledge read failed: %v, want cached", first["state"])
	}
	until(t, msgs, 2*vaultPollEvery*time.Second+time.Second, "vaulted", func(m map[string]any) bool { return m["state"] == "vaulted" })
}
