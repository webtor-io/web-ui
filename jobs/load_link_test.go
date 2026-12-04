package j

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/services/api"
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
