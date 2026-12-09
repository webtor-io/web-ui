package j

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sirupsen/logrus/hooks/test"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/api/linktest"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/metrics/metricstest"
	"github.com/webtor-io/web-ui/services/web"
)

// A link the form passed under LINKS goes to rest-api as the POST body, with
// no lookup by hash before it, in a run of its own that is not kept for
// replay: its id is the visitor's and a nonce, never sha1("/<lang>"), which
// every address in a language would share.
func TestLinkLoad(t *testing.T) {
	const link = "https://example.org/t/1-name"
	const h = "0123456789abcdef0123456789abcdef01234567"
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/resource" {
			t.Errorf("unexpected %v %v: a link has no lookup", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if b, _ := io.ReadAll(r.Body); string(b) != link {
			t.Errorf("body %q, want the trimmed link", b)
		}
		_, _ = w.Write([]byte(`{"id":"` + h + `","name":"n"}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{Uid: "u1"}}
	opened := func() float64 {
		return metricstest.Counter(t, "webui_link_opened_total", map[string]string{"kind": "torrent"})
	}
	before := opened()
	args := &scripts.LoadArgs{Query: " " + link + "\n", Link: true, Source: "site"}
	run, hash, err := jobs.Load(context.Background(), wc, args)
	if err != nil || hash != "" {
		t.Fatalf("hash %q err %v", hash, err)
	}
	id := st.waitClosed(t, "the link")
	if id != run.ID || id == loadJobID(wc, args, "") {
		t.Errorf("job id %s: not the link's own (sha1(/en) is %s)", id, loadJobID(wc, args, ""))
	}
	if !hasItem(st.log(id), func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+h }) {
		t.Errorf("no redirect to /%s: %+v", h, st.log(id))
	}
	if run.Cacheable() {
		t.Error("a link's run is kept for replay")
	}
	if got := opened() - before; got != 1 {
		t.Errorf("webui_link_opened_total moved by %v, want 1", got)
	}
	again, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: link, Link: true, Source: "site"})
	if err != nil {
		t.Fatal(err)
	}
	st.waitClosed(t, "the same link again")
	if again.ID == run.ID {
		t.Error("two submits of one link share a job")
	}
}

// A link's redirect carries the own add signed for the visitor's session key
// (a guest behind RESOURCE_LINKS_REQUIRE_SIGN_IN opens what they added);
// without a key it is the plain resource page, as before.
func TestLinkRedirectCarriesTheOwnAdd(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + h + `"}`))
	}), st)()
	jobs.secret = "s"
	redirectOf := func(query, ownKey string) string {
		t.Helper()
		if _, _, err := jobs.Load(context.Background(), &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
			&scripts.LoadArgs{Query: query, Link: true, OwnKey: ownKey, Source: "site"}); err != nil {
			t.Fatal(err)
		}
		for _, i := range st.log(st.waitClosed(t, query)) {
			if i.Level == job.Redirect {
				return i.Location
			}
		}
		t.Fatal("no redirect")
		return ""
	}
	redirect := func(ownKey string) string { t.Helper(); return redirectOf("https://example.org/t/1", ownKey) }
	loc := redirect("k")
	tok, ok := strings.CutPrefix(loc, "/"+h+"?"+session.OwnAddParam+"=")
	if !ok {
		t.Fatalf("Location %q, want /%s?own=<token>", loc, h)
	}
	if err := session.CheckOwnAdd("s", tok, "k", h, time.Now()); err != nil {
		t.Errorf("the redirect's token: %v", err)
	}
	if loc := redirect(""); loc != "/"+h {
		t.Errorf("no own key: Location %q, want /%s", loc, h)
	}
	// A hash token wins (§4в): the hash's shared run, replayed to whoever
	// loads it next, carries nobody's token.
	if loc := redirectOf("https://example.org/dl/"+h+".torrent", "k"); loc != "/"+h {
		t.Errorf("hash token: Location %q, want /%s", loc, h)
	}
	// No secret to sign with: the page still opens (for a guest, the sign-in).
	jobs.secret = ""
	if loc := redirect("k"); loc != "/"+h {
		t.Errorf("unsigned: Location %q, want /%s", loc, h)
	}
}

// A link the form posted from the demo menu (LoadArgs.Demo, the example's
// key) carries a demo token on its redirect: the resource rest-api gave for
// the example's address, signed for anyone, so the page drops its ads and
// shows the example's credit. With an own key too, both ride along. Not on a
// hash token's shared run, and not unsigned.
func TestLinkRedirectCarriesTheDemo(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + h + `"}`))
	}), st)()
	jobs.secret = "s"
	redirect := func(query, ownKey, demo string) url.Values {
		t.Helper()
		if _, _, err := jobs.Load(context.Background(), &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
			&scripts.LoadArgs{Query: query, Link: true, OwnKey: ownKey, Demo: demo, Source: "site"}); err != nil {
			t.Fatal(err)
		}
		for _, i := range st.log(st.waitClosed(t, query)) {
			if i.Level == job.Redirect {
				path, raw, _ := strings.Cut(i.Location, "?")
				if path != "/"+h {
					t.Errorf("Location %q, want /%s", i.Location, h)
				}
				q, err := url.ParseQuery(raw)
				if err != nil {
					t.Fatal(err)
				}
				return q
			}
		}
		t.Fatal("no redirect")
		return nil
	}
	q := redirect("https://example.org/p", "", "k1")
	if key, err := session.CheckDemo("s", q.Get(session.DemoParam), h, time.Now()); err != nil || key != "k1" {
		t.Errorf("the demo token: key %q, %v", key, err)
	}
	if q.Has(session.OwnAddParam) {
		t.Error("no own key, an own token")
	}
	q = redirect("https://example.org/p", "ok", "k1")
	if !q.Has(session.DemoParam) || session.CheckOwnAdd("s", q.Get(session.OwnAddParam), "ok", h, time.Now()) != nil {
		t.Errorf("own key and demo: %v", q)
	}
	if q := redirect("https://example.org/p", "", ""); len(q) != 0 {
		t.Errorf("not from the menu: %v", q)
	}
	if q := redirect("https://example.org/dl/"+h+".torrent", "", "k1"); len(q) != 0 {
		t.Errorf("hash token: %v, want the shared run's plain redirect", q)
	}
	jobs.secret = ""
	if q := redirect("https://example.org/p", "", "k1"); len(q) != 0 {
		t.Errorf("unsigned: %v", q)
	}
}

// rest-api's coded refusal of a link is the private card's path (texts:
// Task 10), counted rejected.
func TestLinkCodedRefusal(t *testing.T) {
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"x","code":"link_none"}`))
	}), st)()
	counted := loadOutcome(t, metrics.JobRejected)
	if _, _, err := jobs.Load(context.Background(), &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
		&scripts.LoadArgs{Query: "https://example.org/t/1", Link: true, Source: "site"}); err != nil {
		t.Fatal(err)
	}
	id := st.waitClosed(t, "the refusal")
	if !hasItem(st.log(id), func(i job.LogItem) bool {
		return i.Template == "load/errors/private" && strings.HasSuffix(i.Body, "link_none #log-load")
	}) {
		t.Errorf("no private card: %+v", st.log(id))
	}
	counted()
}

// "Open the new version" sends link:<ID> to rest-api as the body, and the
// visitor lands on the ID rest-api answers.
func TestLinkNewVersion(t *testing.T) {
	const old, fresh = "a71016d624820123456789abcdef0123456789ab", "a71016d62482ba9876543210fedcba9876543210"
	var bodies []string
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		_, _ = w.Write([]byte(`{"id":"` + fresh + `","name":"b.mp4"}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{Uid: "u1"}}
	if _, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: "link:" + old, Link: true, Source: "site"}); err != nil {
		t.Fatal(err)
	}
	id := st.waitClosed(t, "the new version")
	if len(bodies) != 1 || bodies[0] != "link:"+old {
		t.Errorf("rest-api got %q, want link:<old id>", bodies)
	}
	if !hasItem(st.log(id), func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+fresh }) {
		t.Errorf("no redirect to the new version: %+v", st.log(id))
	}
}

// The source no longer gives the file: rest-api's link_gone is a refusal
// (rejected), not a failure of the job.
func TestLinkNewVersionGone(t *testing.T) {
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"x","code":"link_gone"}`))
	}), st)()
	counted := loadOutcome(t, metrics.JobRejected)
	hook := test.NewGlobal()
	if _, _, err := jobs.Load(context.Background(), &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
		&scripts.LoadArgs{Query: "link:a71016d624820123456789abcdef0123456789ab", Link: true, Source: "site"}); err != nil {
		t.Fatal(err)
	}
	id := st.waitClosed(t, "the refusal")
	if !hasItem(st.log(id), func(i job.LogItem) bool {
		return i.Template == "load/errors/private" && strings.HasSuffix(i.Body, "link_gone #log-load")
	}) {
		t.Errorf("no private card: %+v", st.log(id))
	}
	if hasItem(st.log(id), func(i job.LogItem) bool { return i.Level == job.Redirect }) {
		t.Errorf("redirect after a gone link: %+v", st.log(id))
	}
	shown := false
	for _, e := range hook.AllEntries() {
		shown = shown || e.Data["err_key"] == "link.gone"
	}
	if !shown {
		t.Error("the card is not link.gone's text")
	}
	counted()
}

// leftBehind is everything a finished run kept where a visitor's address must
// not be: the job log (Redis in production) and every logrus entry.
func leftBehind(st *memStorage, id string, hook *test.Hook) string {
	b, _ := json.Marshal(st.log(id))
	out := string(b)
	for _, e := range hook.AllEntries() {
		out += e.Message + fmt.Sprint(e.Data)
	}
	return out
}

// The link is in the POST body and in this browser's answer only: never in
// the job log (Redis), the logger, a card or an error (§11, Ф60 §15). The
// old rest-api's refusal keeps scheme://host, as the form's refusal does.
// rest-api's answers that quote the link (linktest.Answers) leave their
// status and code, never their text.
func TestLinkLeavesNoAddressBehind(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	const link = linktest.Link
	type answer struct {
		name, want string
		hostOK     bool
		answer     http.HandlerFunc
		wait       time.Duration
	}
	answers := []answer{
		{"opened", "", false, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"id":"` + h + `"}`)) }, 0},
		{"old rest-api", "", true, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"failed to parse torrent: x"}`))
		}, 0},
		{"no answer in time", "", false, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body) // else the server never notices the client gone
			<-r.Context().Done()
		}, 100 * time.Millisecond},
	}
	for _, a := range linktest.Answers {
		answers = append(answers, answer{a.Name, a.Want, false, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(a.Status)
			_, _ = w.Write([]byte(a.Body))
		}, 0})
	}
	for _, c := range answers {
		t.Run(c.name, func(t *testing.T) {
			hook := test.NewGlobal()
			st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
			jobs := testJobsWith(t, c.answer, st)()
			_, _, err := jobs.Load(context.Background(), &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
				&scripts.LoadArgs{Query: link, Link: true, MagnetWait: c.wait, Source: "site"})
			if err != nil {
				t.Fatal(err)
			}
			out := leftBehind(st, st.waitClosed(t, c.name), hook)
			if left := linktest.LeftBehind(out, c.hostOK); len(left) > 0 {
				t.Errorf("%q left behind:\n%s", left, out)
			}
			if !strings.Contains(out, c.want) {
				t.Errorf("no %q in the error:\n%s", c.want, out)
			}
		})
	}
	// The ten-minute retry of a chosen torrent sends its pick again, or it
	// gets the choice card back and the choice its ordinary minute.
	d := newMagnetErrorData(&scripts.LoadArgs{Query: link, Link: true, Pick: h}, &scripts.MagnetError{Kind: "dead"}, "")
	if d.Magnet != "" || d.Pick != h {
		t.Errorf("the dead card of a link carries %q and pick %q, want nothing and %s", d.Magnet, d.Pick, h)
	}
	if out := magnetCard(t)("en", d); !strings.Contains(out, `<input type="hidden" name="pick" value="`+h+`" />`) {
		t.Errorf("the retry sends no pick:\n%s", out)
	}
}

func TestLinkLoadsPerPod(t *testing.T) {
	const h = "0123456789abcdef0123456789abcdef01234567"
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + h + `"}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{}}
	link := func() error {
		_, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: "https://example.org/t/1", Link: true, Source: "site"})
		return err
	}
	jobs.linkRuns.Store(linkJobsPerPod)
	if err := link(); !errors.Is(err, ErrLinkBusy) || web.ClassifyError(err) != "link.busy" {
		t.Fatalf("over the cap: %v", err)
	}
	// A refusal gives its slot back, or each one eats a slot for good.
	if n := jobs.linkRuns.Load(); n != linkJobsPerPod {
		t.Fatalf("after a refusal the pod holds %d slots, want %d", n, linkJobsPerPod)
	}
	if _, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: "magnet:?xt=urn:btih:" + h, Source: "site"}); err != nil {
		t.Errorf("a magnet counts against the link cap: %v", err)
	}
	st.waitClosed(t, "the magnet")
	jobs.linkRuns.Store(linkJobsPerPod - 1)
	if err := link(); err != nil {
		t.Fatal(err)
	}
	st.waitClosed(t, "the 20th link")
	for deadline := time.Now().Add(2 * time.Second); jobs.linkRuns.Load() != linkJobsPerPod-1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the slot was not given back: %d", jobs.linkRuns.Load())
		}
	}
}

// "Add it to My files" is advised only where uploads are on.
func TestLinkCardOwnFileFollowsUploads(t *testing.T) {
	pe := &api.PrivateError{Status: 422, Code: "link_file"}
	off := privateRefusalCard(pe, false, false, "")
	if off.OwnFile {
		t.Errorf("uploads off: OwnFile %v", off.OwnFile)
	}
	on := privateRefusalCard(pe, false, true, "")
	if !on.OwnFile || on.Target != "#log-load" {
		t.Errorf("uploads on: %+v", on)
	}
}

// The pick card holds names, sizes and infohashes: no magnet (a page's
// magnets carry private trackers' keys) and no link, in the job log (Redis)
// and in the logger alike. Its button sends the same link with pick.
func TestLinkPickKeepsNoMagnet(t *testing.T) {
	const h1, h2 = "0123456789abcdef0123456789abcdef01234567", "89abcdef0123456789abcdef0123456789abcdef"
	const link = "https://tracker.invalid/forum/KEY0123?passkey=SECRET0"
	var picks []string
	hook := test.NewGlobal()
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		picks = append(picks, r.URL.Query().Get("pick"))
		if r.URL.Query().Get("pick") == h2 {
			_, _ = w.Write([]byte(`{"id":"` + h2 + `"}`))
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"x","code":"link_several","candidates":[` +
			`{"name":"One","size":7516192768,"infohash":"` + h1 + `"},{"name":"Two","size":2576980378,"infohash":"` + h2 + `"}]}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{}}
	counted := loadOutcome(t, metrics.JobRejected)
	run, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: link, Link: true, Source: "site"})
	if err != nil {
		t.Fatal(err)
	}
	id := st.waitClosed(t, "the pick")
	counted()
	l := st.log(id)
	if !hasItem(l, func(i job.LogItem) bool { return i.Template == "load/errors/link_pick" && i.Body == "pick "+h1+" "+h2 }) {
		t.Errorf("no pick card: %+v", l)
	}
	out := leftBehind(st, id, hook)
	for _, w := range []string{"magnet:", "tracker.invalid", "KEY0123", "SECRET0"} {
		if strings.Contains(out, w) {
			t.Errorf("%q in the job log or the logger:\n%s", w, out)
		}
	}
	if run.Cacheable() {
		t.Error("the pick card is kept for replay")
	}
	if _, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: link, Link: true, Pick: h2, Source: "site"}); err != nil {
		t.Fatal(err)
	}
	id = st.waitClosed(t, "the picked one")
	if !hasItem(st.log(id), func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+h2 }) || picks[len(picks)-1] != h2 {
		t.Errorf("the pick did not reach rest-api: %v %+v", picks, st.log(id))
	}
}

// A post with several clips: the card picks by position (a clip has no
// infohash), the post's address stays out of the log, and the chosen number
// reaches rest-api with the same link.
func TestLinkPickOfAPost(t *testing.T) {
	const id = "a71016d62482a5939f139a2e6119b74b34ee2998"
	const link = "https://video.example.org/p/abc123"
	var picks []string
	hook := test.NewGlobal()
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("pick") {
			picks = append(picks, r.URL.Query().Get("pick"))
			_, _ = w.Write([]byte(`{"id":"` + id + `","name":"Launch.mp4","link":{"kind":"clip","host":"video.example.org"}}`))
			return
		}
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"x","code":"link_several","candidates":[` +
			`{"name":"Launch","size":0,"infohash":"","pick":"0","duration":47},{"name":"Landing","size":0,"infohash":"","pick":"1"}]}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{}}
	if _, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: link, Link: true, Source: "site"}); err != nil {
		t.Fatal(err)
	}
	first := st.waitClosed(t, "the post")
	if !hasItem(st.log(first), func(i job.LogItem) bool { return i.Template == "load/errors/link_pick" && i.Body == "pick 0 1" }) {
		t.Errorf("no pick card by position: %+v", st.log(first))
	}
	if out := leftBehind(st, first, hook); strings.Contains(out, "abc123") {
		t.Errorf("the post's address in the job log or the logger:\n%s", out)
	}
	if _, _, err := jobs.Load(context.Background(), wc, &scripts.LoadArgs{Query: link, Link: true, Pick: "0", Source: "site"}); err != nil {
		t.Fatal(err)
	}
	second := st.waitClosed(t, "the picked clip")
	if len(picks) != 1 || picks[0] != "0" {
		t.Errorf("rest-api got picks %q, want [0]", picks)
	}
	if !hasItem(st.log(second), func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+id }) {
		t.Errorf("no redirect to /%s: %+v", id, st.log(second))
	}
}

// A link to a media file (a resource of the link class) counts as media and
// leaves the torrent series alone; the redirect goes to its page.
func TestLinkLoadCountsMedia(t *testing.T) {
	const id = "a71016d624820123456789abcdef0123456789ab"
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + id + `","name":"b.mp4","link":{"kind":"direct","host":"files.example.org"}}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{Uid: "u1"}}
	count := func(kind string) float64 {
		return metricstest.Counter(t, "webui_link_opened_total", map[string]string{"kind": kind})
	}
	media, torrent := count(metrics.LinkKindMedia), count(metrics.LinkKindTorrent)
	if _, _, err := jobs.Load(context.Background(), wc,
		&scripts.LoadArgs{Query: "https://files.example.org/a/b.mp4", Link: true, Source: "site"}); err != nil {
		t.Fatal(err)
	}
	log := st.log(st.waitClosed(t, "the media link"))
	if !hasItem(log, func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+id }) {
		t.Errorf("no redirect to /%s: %+v", id, log)
	}
	if got := count(metrics.LinkKindMedia) - media; got != 1 {
		t.Errorf("media moved by %v, want 1", got)
	}
	if got := count(metrics.LinkKindTorrent) - torrent; got != 0 {
		t.Errorf("torrent moved by %v, want 0", got)
	}
}

// rest-api's link.kind says a clip (url-import Э4); a kind web-ui does not
// know is a link all the same and counts as media: a label is never taken
// from the answer.
func TestLinkLoadCountsClip(t *testing.T) {
	const id = "a71016d62482a5939f139a2e6119b74b34ee2998"
	count := func(kind string) float64 {
		return metricstest.Counter(t, "webui_link_opened_total", map[string]string{"kind": kind})
	}
	var answer atomic.Value // one runner (testJobsWith chdirs), the kind switched between runs
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"` + id + `","name":"Launch.mp4","link":{"kind":"` + answer.Load().(string) + `","host":"video.example.org"}}`))
	}), st)()
	for _, c := range []struct{ kind, counted string }{{"clip", metrics.LinkKindClip}, {"build", metrics.LinkKindMedia}} {
		answer.Store(c.kind)
		kinds := []string{metrics.LinkKindTorrent, metrics.LinkKindMedia, metrics.LinkKindClip}
		before := map[string]float64{}
		for _, k := range kinds {
			before[k] = count(k)
		}
		if _, _, err := jobs.Load(context.Background(), &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
			&scripts.LoadArgs{Query: "https://video.example.org/p/abc123", Link: true, Source: "site"}); err != nil {
			t.Fatal(err)
		}
		if l := st.log(st.waitClosed(t, c.kind)); !hasItem(l, func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+id }) {
			t.Errorf("%s: no redirect: %+v", c.kind, l)
		}
		for _, k := range kinds {
			want := 0.0
			if k == c.counted {
				want = 1
			}
			if got := count(k) - before[k]; got != want {
				t.Errorf("%s: %s moved by %v, want %v", c.kind, k, got, want)
			}
		}
	}
	if count("build") != 0 {
		t.Error(`kind="build" series exists: the label came from the answer`)
	}
}

// "Open the new version" of a clip: rest-api reads the post again by the
// clip's key and answers the ID of the version it serves now, or refuses it
// with a clip's code, which is the private card (rejected), never a redirect.
func TestLinkNewVersionOfAClip(t *testing.T) {
	const old, fresh = "a71016d6248214a26415ee5f83954927482b2d92", "a71016d62482a5939f139a2e6119b74b34ee2998"
	var refuse atomic.Bool
	st := &memStorage{logs: map[string][]job.LogItem{}, closed: make(chan string, 8)}
	jobs := testJobsWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if b, _ := io.ReadAll(r.Body); string(b) != "link:"+old {
			t.Errorf("rest-api got %q, want link:<old id>", b)
		}
		if refuse.Load() {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":"x","code":"link_clip_noformat"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"` + fresh + `","name":"Launch.mp4","link":{"kind":"clip","host":"video.example.org","secure":true}}`))
	}), st)()
	wc := &web.Context{Lang: "en", ApiClaims: &api.Claims{}}
	args := func() *scripts.LoadArgs { return &scripts.LoadArgs{Query: "link:" + old, Link: true, Source: "site"} }
	clips := func() float64 {
		return metricstest.Counter(t, "webui_link_opened_total", map[string]string{"kind": metrics.LinkKindClip})
	}
	before := clips()
	if _, _, err := jobs.Load(context.Background(), wc, args()); err != nil {
		t.Fatal(err)
	}
	if l := st.log(st.waitClosed(t, "the new version")); !hasItem(l, func(i job.LogItem) bool { return i.Level == job.Redirect && i.Location == "/"+fresh }) {
		t.Errorf("no redirect to the new version: %+v", l)
	}
	if got := clips() - before; got != 1 {
		t.Errorf("clip moved by %v, want 1", got)
	}
	refuse.Store(true)
	counted := loadOutcome(t, metrics.JobRejected)
	hook := test.NewGlobal()
	if _, _, err := jobs.Load(context.Background(), wc, args()); err != nil {
		t.Fatal(err)
	}
	id := st.waitClosed(t, "the refusal")
	if !hasItem(st.log(id), func(i job.LogItem) bool {
		return i.Template == "load/errors/private" && strings.HasSuffix(i.Body, "link_clip_noformat #log-load")
	}) {
		t.Errorf("no private card: %+v", st.log(id))
	}
	if hasItem(st.log(id), func(i job.LogItem) bool { return i.Level == job.Redirect }) {
		t.Errorf("redirect after a refused clip: %+v", st.log(id))
	}
	shown := false
	for _, e := range hook.AllEntries() {
		shown = shown || e.Data["err_key"] == "link.clip_noformat"
	}
	if !shown {
		t.Error("the card is not link.clip_noformat's text")
	}
	counted()
	// A refused clip opened nothing: the counter stays where the new
	// version put it.
	if got := clips() - before; got != 1 {
		t.Errorf("after the refusal clip moved by %v, want 1", got)
	}
}
