package gift

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/payments"
)

var giverNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// silverPass is a catalog whose current gift is 2 weeks of Silver.
func silverPass() *payments.Catalog {
	return &payments.Catalog{Tiers: tiers(), FriendsPass: &payments.FriendsPass{TierID: 2, TierName: "silver", Days: 14}}
}

// giverGate is an open gate with a catalog client over cat, loaded or not,
// whose pass client calls the webhook at baseURL.
func giverGate(baseURL string, cat *payments.Catalog, load bool) *Gifts {
	g := giving(cat, load)
	g.pass = payments.NewPassWith(baseURL)
	g.domain = "https://webtor.example"
	g.now = func() time.Time { return giverNow }
	return g
}

func giver() *auth.User {
	pid := "p-1"
	return &auth.User{ID: uuid.NewV4(), Email: "Giver@Example.com ", PatreonUserID: &pid}
}

const giverActive = `{"state":"active","tier_id":2,"limit":3,"used":1,"links":[]}`

func TestGiverCatalogStates(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/giver": giverActive})
	u := giver()
	free := data("free", 0, nil)

	if g := giverGate(wh.srv.URL, silverPass(), false).Giver(context.Background(), u, free); g == nil || g.State != "unavailable" {
		t.Errorf("catalog not loaded: %+v, want unavailable", g)
	}
	if g := giverGate(wh.srv.URL, &payments.Catalog{Tiers: tiers()}, true).Giver(context.Background(), u, free); g != nil {
		t.Errorf("catalog without friends_pass: %+v, want no block", g)
	}
	if n := wh.total(); n != 0 {
		t.Errorf("the webhook was asked %d times without a gift in the catalog", n)
	}

	g := giverGate(wh.srv.URL, silverPass(), true).Giver(context.Background(), u, free)
	if g == nil || g.State != "active" || g.Tier != "Silver" || g.Unit != "weeks" || g.N != 2 {
		t.Fatalf("catalog with friends_pass: %+v", g)
	}
	if n := wh.hit("/pass/giver"); n != 1 {
		t.Errorf("/pass/giver asked %d times, want 1", n)
	}
	// The email verbatim: the string claims-provider is asked with.
	b := wh.body("/pass/giver")
	if b["user_id"] != u.ID.String() || b["email"] != u.Email || b["patreon_user_id"] != *u.PatreonUserID {
		t.Errorf("giver body %v", b)
	}

	var none *Gifts
	if g := none.Giver(context.Background(), u, free); g != nil {
		t.Errorf("no gate: %+v", g)
	}
}

func TestGiverStates(t *testing.T) {
	ask := func(answer string, d *claims.Data) *GiftGiver {
		t.Helper()
		wh := newWebhook(t, map[string]string{"/pass/giver": answer})
		return giverGate(wh.srv.URL, silverPass(), true).Giver(context.Background(), giver(), d)
	}
	free := data("free", 0, nil)

	a, b := ask(giverActive, free), ask(giverActive, free)
	if a == nil || a.State != "active" || a.Left != 2 || a.Limit != 3 || a.Unlimited {
		t.Fatalf("active 1 of 3: %+v", a)
	}
	if a.LinkID == "" || a.LinkID == b.LinkID {
		t.Errorf("every render needs its own link id: %q, %q", a.LinkID, b.LinkID)
	}
	if _, err := uuid.FromString(a.LinkID); err != nil {
		t.Errorf("link id %q is not a uuid", a.LinkID)
	}
	// The month of the limit is UTC: the next one starts 2027-01-01 00:00Z.
	if html := string(a.NextMonthHTML); !strings.Contains(html, `datetime="2027-01-01T00:00:00Z"`) || !strings.Contains(html, `data-localize-date="datetime"`) {
		t.Errorf("NextMonthHTML %q", html)
	}

	if g := ask(`{"state":"active","tier_id":2,"limit":3,"used":4}`, free); g == nil || g.Left != 0 || g.Limit != 3 {
		t.Errorf("used 4 of 3: %+v", g)
	}
	// The test giver: limit 0, no limit at all.
	if g := ask(`{"state":"active","tier_id":3,"unlimited":true,"limit":0,"used":7}`, free); g == nil || g.State != "active" || !g.Unlimited || g.LinkID == "" {
		t.Errorf("unlimited: %+v", g)
	}

	silver := data("silver", 2, nil)
	gifted := data("silver", 2, &proto.Pass{ExpiresAt: ts(giverNow.Add(48 * time.Hour))})
	for _, c := range []struct {
		name, answer string
		d            *claims.Data
		want         string // "" = no block
	}{
		{"paused", `{"state":"paused","tier_id":0,"links":[]}`, free, "paused"},
		{"pays bronze", `{"state":"none","tier_id":1}`, data("bronze", 1, nil), "below"},
		{"a tier without paying: trial", `{"state":"none","tier_id":0}`, silver, "trial"},
		{"a tier from a gift", `{"state":"none","tier_id":0}`, gifted, ""},
		{"free", `{"state":"none","tier_id":0}`, free, ""},
		{"unknown state", `{"state":"frozen","tier_id":2}`, free, "unavailable"},
	} {
		g := ask(c.answer, c.d)
		switch {
		case c.want == "" && g != nil:
			t.Errorf("%s: %+v, want no block", c.name, g)
		case c.want != "" && (g == nil || g.State != c.want):
			t.Errorf("%s: %+v, want %s", c.name, g, c.want)
		}
	}

	// Paused: the links sent stay listed, but a waiting one has no address to
	// copy — it cannot be activated until the membership resumes.
	paused := ask(`{"state":"paused","tier_id":0,"links":[
		{"link_id":"l1","code":"`+giftCode+`","state":"active","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-12-16T12:00:00Z","expires_at":"2027-01-15T12:00:00Z","redeemed_at":null},
		{"link_id":"l2","state":"redeemed","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-12-02T08:00:00Z","expires_at":"2027-01-01T08:00:00Z","redeemed_at":"2026-12-05T09:30:00Z"},
		{"link_id":"l3","state":"expired","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-10-20T10:00:00Z","expires_at":"2026-11-19T10:00:00Z","redeemed_at":null}
	]}`, free)
	if paused == nil || paused.State != "paused" || len(paused.Links) != 3 {
		t.Fatalf("paused with 3 links: %+v", paused)
	}
	if l := paused.Links[0]; l.State != "active" || l.URL != "" || !strings.Contains(string(l.AtHTML), `datetime="2027-01-15T12:00:00Z"`) {
		t.Errorf("paused, a waiting link: %+v, want its deadline and no URL", l)
	}
	if paused.Links[1].State != "redeemed" || paused.Links[2].State != "expired" {
		t.Errorf("paused links: %+v", paused.Links)
	}

	wh := newWebhook(t, nil)
	wh.status = http.StatusServiceUnavailable
	if g := giverGate(wh.srv.URL, silverPass(), true).Giver(context.Background(), giver(), free); g == nil || g.State != "unavailable" {
		t.Errorf("webhook 503: %+v, want unavailable", g)
	}
}

func TestGiverLinks(t *testing.T) {
	wh := newWebhook(t, map[string]string{"/pass/giver": `{"state":"active","tier_id":2,"limit":3,"used":3,"links":[
		{"link_id":"l1","code":"` + giftCode + `","state":"active","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-12-16T12:00:00Z","expires_at":"2027-01-15T12:00:00Z","redeemed_at":null},
		{"link_id":"l2","code":"BBBBBBBBBBBBBBBBBBBBBBBBBB","state":"redeemed","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-12-02T08:00:00Z","expires_at":"2027-01-01T08:00:00Z","redeemed_at":"2026-12-05T09:30:00Z"},
		{"link_id":"l3","state":"expired","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-10-20T10:00:00Z","expires_at":"2026-11-19T10:00:00Z","redeemed_at":null},
		{"link_id":"l4","state":"revoked","tier_id":2,"tier_name":"silver","days":14,"created_at":"2026-12-01T10:00:00Z","expires_at":"2026-12-31T10:00:00Z","redeemed_at":null}
	]}`})
	g := giverGate(wh.srv.URL, silverPass(), true).Giver(context.Background(), giver(), data("free", 0, nil))
	if g == nil || len(g.Links) != 4 {
		t.Fatalf("giver %+v, want 4 links", g)
	}
	for i, want := range []struct{ state, url, at string }{
		{"active", "https://webtor.example/gift/" + giftCode, "2027-01-15T12:00:00Z"},
		{"redeemed", "", "2026-12-05T09:30:00Z"},
		{"expired", "", "2026-11-19T10:00:00Z"},
		{"revoked", "", ""},
	} {
		l := g.Links[i]
		if l.State != want.state || l.URL != want.url {
			t.Errorf("link %d: %+v, want state %s url %q", i, l, want.state, want.url)
		}
		if want.at == "" && l.AtHTML != "" || want.at != "" && !strings.Contains(string(l.AtHTML), `datetime="`+want.at+`"`) {
			t.Errorf("link %d (%s): AtHTML %q, want %q", i, l.State, l.AtHTML, want.at)
		}
	}
}

func TestCreateLinkIsIdempotentPerForm(t *testing.T) {
	id := uuid.NewV4().String()
	linkPath := "/pass/link/" + id
	okLink := `{"ok":true,"link":{"link_id":"` + id + `","code":"` + giftCode + `","state":"active","tier_id":2,"tier_name":"silver","days":14,"expires_at":"2027-01-16T12:00:00Z"}}`
	// session is a fresh handler (its own in-process limiter bucket) and a
	// signed-in session; send posts the create form with a link id.
	session := func(g func(string) *Gifts, answer string, status int) (*webhook, *models.User, func(string) *httptest.ResponseRecorder) {
		t.Helper()
		wh := newWebhook(t, map[string]string{linkPath: answer})
		wh.status = status
		r := newEngine(t, g(wh.srv.URL), &fakes{})
		u := viewer()
		token, cookie := pageToken(t, r, u, "/gift/x")
		return wh, u, func(linkID string) *httptest.ResponseRecorder {
			w, _ := do(t, r, u, "/profile/gift/link", url.Values{"_csrf": {token}, "link_id": {linkID}}, cookie)
			return w
		}
	}
	gate := func(base string) *Gifts { return giverGate(base, silverPass(), true) }
	wantRedirect := func(name string, w *httptest.ResponseRecorder, errKey string) {
		t.Helper()
		loc := w.Header().Get("Location")
		switch {
		case w.Code != http.StatusFound:
			t.Errorf("%s: got %d, want 302", name, w.Code)
		case errKey == "" && strings.Contains(loc, "err="):
			t.Errorf("%s: Location %q, want no error", name, loc)
		case errKey != "" && !strings.Contains(loc, "err="+errKey):
			t.Errorf("%s: Location %q, want err=%s", name, loc, errKey)
		}
	}

	// A double click sends one form twice: one link id, which the webhook
	// keeps as one link.
	wh, u, send := session(gate, okLink, 0)
	wantRedirect("first", send(id), "")
	wantRedirect("second", send(id), "")
	if n := wh.hit(linkPath); n != 2 {
		t.Errorf("PUT %s %d times, want 2", linkPath, n)
	}
	// The email verbatim: the string claims-provider is asked with.
	if b := wh.body(linkPath); b["user_id"] != u.UserID.String() || b["email"] != u.Email || b["patreon_user_id"] != "" {
		t.Errorf("link body %v", b)
	}

	wh, _, send = session(gate, okLink, 0)
	if w := send("x"); w.Code != http.StatusBadRequest {
		t.Errorf("link_id x: got %d, want 400", w.Code)
	}
	if n := wh.total(); n != 0 {
		t.Errorf("link_id x asked the webhook %d times", n)
	}

	for _, c := range []struct {
		answer string
		status int
		want   string
	}{
		{`{"ok":false,"reason":"limit"}`, 0, "profile.gift.refused.limit"},
		{`{"ok":false,"reason":"not_paying"}`, 0, "profile.gift.refused.notPaying"},
		{`{"ok":false,"reason":"something_new"}`, 0, "profile.gift.unavailable"},
		{"", http.StatusServiceUnavailable, "profile.gift.unavailable"},
	} {
		_, _, send = session(gate, c.answer, c.status)
		wantRedirect(c.answer, send(id), c.want)
	}

	wh, _, send = session(gate, okLink, 0)
	for i := 1; i <= 5; i++ {
		wantRedirect("in a row", send(id), "")
	}
	wantRedirect("the 6th in a row", send(id), "profile.gift.tooOften")
	if n := wh.hit(linkPath); n != 5 {
		t.Errorf("PUT %d times, want 5: the limiter stops before the webhook", n)
	}

	// Without a catalog client nothing is given: no route to speak of.
	noCatalog := func(base string) *Gifts {
		g := gate(base)
		g.offers = nil
		return g
	}
	wh, _, send = session(noCatalog, okLink, 0)
	if w := send(id); w.Code != http.StatusNotFound || wh.total() != 0 {
		t.Errorf("without Giving: got %d, %d webhook calls; want 404, none", w.Code, wh.total())
	}
}
