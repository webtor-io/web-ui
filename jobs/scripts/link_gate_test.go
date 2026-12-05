package scripts

import (
	"context"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-contrib/multitemplate"
	"github.com/pkg/errors"
	"github.com/prometheus/client_golang/prometheus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/job"
	"github.com/webtor-io/web-ui/services/metrics"
	tpl "github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

const (
	gateLinkID    = "a71016d624820123456789abcdef0123456789ab"
	gateTorrentID = "0123456789abcdef0123456789abcdef01234567"
)

// precheckCount is webui_link_precheck_total{class} on the default registry.
func precheckCount(t *testing.T, class string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		if f.GetName() != "webui_link_precheck_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "class" && l.GetValue() == class {
					return m.GetCounter().GetValue()
				}
			}
		}
	}
	t.Fatalf("no webui_link_precheck_total{class=%q}", class)
	return 0
}

// A link's action asks its source for a byte first; a refusal comes back
// typed with its class and wait, and is counted. A torrent is not asked.
func TestLinkGate(t *testing.T) {
	var status, asked atomic.Int32
	status.Store(http.StatusFailedDependency)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if s := status.Load(); s == http.StatusFailedDependency {
			w.Header().Set("X-Link-Error", "unreachable")
			w.Header().Set("Retry-After", "30")
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	s := &ActionScript{api: directAPI(t), c: &web.Context{Lang: "en"}, i18n: i18n.New(os.DirFS("../../locales"))}
	j := job.New(context.Background(), "t", "test", nil, &job.NilStorage{}, false, nil)
	u := srv.URL + "/link/" + gateLinkID + "/b.mp4?token=t"

	before := precheckCount(t, "unreachable")
	isLink, err := s.linkGate(context.Background(), j, gateLinkID, u)
	var lse *LinkSourceError
	if !isLink || !errors.As(err, &lse) || *lse != (LinkSourceError{Class: "unreachable", RetryAfter: "30"}) {
		t.Fatalf("refusal: %v, %v, want true and the unreachable source error with its wait", isLink, err)
	}
	if got := precheckCount(t, "unreachable"); got != before+1 {
		t.Errorf("unreachable = %v, want %v", got, before+1)
	}

	status.Store(http.StatusPartialContent)
	if isLink, err := s.linkGate(context.Background(), j, gateLinkID, u); !isLink || err != nil {
		t.Errorf("the byte: %v, %v, want true, nil", isLink, err)
	}

	n := asked.Load()
	if isLink, err := s.linkGate(context.Background(), j, gateTorrentID, u); isLink || err != nil {
		t.Errorf("a torrent: %v, %v, want false, nil", isLink, err)
	}
	if asked.Load() != n {
		t.Error("a torrent's action asked the proxy")
	}
}

// A transport failure of the pre-check logs its cause, so Loki can tell a
// refused connection from a deadline, and the cause carries no URL: not the
// path, the file name nor the token (the proxy's host:port in a dial error is
// ours, not the viewer's).
func TestLinkGateLogsTheCauseWithoutTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	u := srv.URL + "/link/" + gateLinkID + "/secret-name.mp4?token=tok123"
	srv.Close() // connection refused
	s := &ActionScript{api: directAPI(t), c: &web.Context{Lang: "en"}, i18n: i18n.New(os.DirFS("../../locales"))}
	j := job.New(context.Background(), "t", "test", nil, &job.NilStorage{}, false, nil)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	var lse *LinkSourceError
	if _, err := s.linkGate(context.Background(), j, gateLinkID, u); !errors.As(err, &lse) || lse.Class != "error" {
		t.Fatalf("err %v, want the error class", err)
	}
	var cause string
	for _, e := range hook.AllEntries() {
		if e.Message == "link precheck refused" {
			cause, _ = e.Data["cause"].(string)
		}
	}
	if !strings.Contains(cause, "refused") {
		t.Errorf("cause %q, want the refused connection", cause)
	}
	for _, leak := range []string{"http", "/link/", "secret-name", "tok123"} {
		if strings.Contains(cause, leak) {
			t.Errorf("cause %q carries %q", cause, leak)
		}
	}
}

// The card of each class: its text, heading, and which buttons it has.
func TestLinkSourceCard(t *testing.T) {
	for _, c := range []struct {
		class, key, title string
		retry, newVersion bool
	}{
		{"gone", "link.gone", "link.title", false, false},
		{"denied", "link.denied", "link.title", true, false},
		{"changed", "link.changed", "link.title", false, true},
		{"no_range", "link.norange", "link.title", false, false},
		{"blocked", "link.blocked", "link.title", false, false},
		{"refused", "link.unavailable", "link.title", false, false},
		{"unreachable", "link.unreachable", "link.titleWait", true, false},
		{"busy", "link.sourceBusy", "link.titleWait", true, false},
		{"off", "link.unavailable", "link.titleWait", false, false},
		{"verdict", "link.unavailable", "link.titleWait", false, false},
		{"other", "link.unavailable", "link.titleWait", false, false},
		{"error", "link.unavailable", "link.titleWait", true, false},
	} {
		d := linkSourceData(c.class)
		if d.Class != c.class || d.Key != c.key || d.Title != c.title || d.Retry != c.retry || d.NewVersion != c.newVersion {
			t.Errorf("%s: %+v, want key %s, title %s, retry %v, new version %v", c.class, d, c.key, c.title, c.retry, c.newVersion)
		}
	}
}

// A link's refusal, and a deadline on a link (no swarm to wait for), draw
// the link's card; a deadline on a torrent stays the no-peers card. Either
// card is left out of the job cache: "Try again" means asking again.
// TestPlayerLinkCardKeysAreTheCards: the player's text of a refusal mid-view
// (LINK_CARD_KEYS in assets/src/js/lib/player/network-recovery.js, by thp's
// X-Link-Error) is this card's, for every class link-seeder names: two copies
// of one table.
func TestPlayerLinkCardKeysAreTheCards(t *testing.T) {
	src, err := os.ReadFile("../../assets/src/js/lib/player/network-recovery.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`export const LINK_CARD_KEYS = \{([^}]*)\}`).FindSubmatch(src)
	if m == nil {
		t.Fatal("no LINK_CARD_KEYS in network-recovery.js")
	}
	js := map[string]string{}
	for _, p := range regexp.MustCompile(`(\w+): '([^']*)'`).FindAllSubmatch(m[1], -1) {
		js[string(p[1])] = string(p[2])
	}
	want := map[string]string{}
	for _, c := range metrics.LinkPrecheckClasses {
		switch c {
		case "ok", "other", "error": // web-ui's own, not X-Link-Error
			continue
		}
		want[c] = linkSourceData(c).Key
	}
	// fmt prints a map's keys sorted.
	if fmt.Sprint(js) != fmt.Sprint(want) {
		t.Errorf("LINK_CARD_KEYS %v, want the cards' keys %v", js, want)
	}
}

func TestLinkErrorsDrawTheLinkCard(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"link_source.html": `{{ define "main" }}{{ .Data.Class }}/{{ .Data.Key }}/{{ .Data.Retry }}{{ end }}`,
		"no_peers.html":    `{{ define "main" }}no_peers{{ end }}`,
	} {
		p := filepath.Join(dir, "templates/views/action/errors", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	tb := tpl.NewManager[*web.Context](multitemplate.NewRenderer()).MustRegisterViews("action/**/*")
	for _, c := range []struct {
		name, id string
		err      error
		tpl      string
		body     string
	}{
		{"a refusal on a link", gateLinkID, &LinkSourceError{Class: "unreachable"}, "action/errors/link_source", "unreachable/link.unreachable/true"},
		{"a deadline on a link", gateLinkID, errors.Wrap(context.DeadlineExceeded, "failed to get probe data"), "action/errors/link_source", "unreachable/link.unreachable/true"},
		{"a deadline on a torrent", gateTorrentID, context.DeadlineExceeded, "action/errors/no_peers", "no_peers"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &ErrorWrapperScript{
				tb:         tb,
				Script:     job.NewScript(func(*job.Job) error { return c.err }),
				c:          &web.Context{Lang: "en"},
				action:     "stream-video",
				resourceId: c.id,
				itemId:     "i1",
			}
			j := job.New(context.Background(), "t", "test", nil, &job.NilStorage{}, false, nil)
			o := j.ObserveLog()
			var cards []string
			done := make(chan struct{})
			go func() {
				defer close(done)
				for l := range o.C {
					if l.Level == job.Custom {
						cards = append(cards, l.Template+" "+l.Body)
					}
				}
			}()
			err := s.Run(context.Background(), j)
			o.Close()
			<-done
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if want := c.tpl + " " + c.body; len(cards) != 1 || cards[0] != want {
				t.Errorf("cards %q, want %q", cards, want)
			}
			if j.Cacheable() {
				t.Error("cacheable: the card would come back on Try again")
			}
		})
	}
}

var untranslated = regexp.MustCompile(`\blink\.[a-zA-Z]|action\.noPeers\.`)

// The real card for each class in every language: no raw key, the retry
// form exactly where the class has one, the class in the shown event, and no
// address of any kind (the job log is public).
func TestLinkSourceCardRenders(t *testing.T) {
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	defer locales.Close()
	helper := i18n.NewHelper(i18n.New(locales.FS()))
	card, err := template.New("link_source.html").Funcs(template.FuncMap{
		"t":        helper.T,
		"langPath": func(lang, p string) string { return p },
	}).ParseFiles("../../templates/views/action/errors/link_source.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	type ctx struct {
		Lang string
		Data *LinkSourceData
	}
	for _, class := range metrics.LinkPrecheckClasses {
		if class == "ok" {
			continue
		}
		d := linkSourceData(class)
		d.Resubmit = Resubmit{Action: "stream-video", Endpoint: "/stream-video", ResourceID: gateLinkID, ItemID: "i1", LogTargetID: "i1"}
		for _, lang := range i18n.SupportedLangs {
			out := renderModal(t, card, lang, &ctx{Lang: lang, Data: &d})
			if m := untranslated.FindString(out); m != "" {
				t.Errorf("%s lang=%s: unresolved key %q", class, lang, m)
			}
			for _, k := range []string{d.Title, d.Key} {
				if !strings.Contains(out, template.HTMLEscapeString(helper.T(lang, k))) {
					t.Errorf("%s lang=%s: no text of %s", class, lang, k)
				}
			}
			if got := strings.Contains(out, "link-source-retry"); got != d.Retry {
				t.Errorf("%s lang=%s: retry form %v, want %v", class, lang, got, d.Retry)
			}
			if d.Retry && !strings.Contains(out, `name="resource-id" value="`+gateLinkID+`"`) {
				t.Errorf("%s lang=%s: the retry form posts no resource-id:\n%s", class, lang, out)
			}
			if !strings.Contains(out, "'link-source-shown', {class: '"+class+"'}") {
				t.Errorf("%s lang=%s: no shown event with the class:\n%s", class, lang, out)
			}
			if got := strings.Contains(out, "link-new-version"); got != d.NewVersion {
				t.Errorf("%s lang=%s: new-version form %v, want %v", class, lang, got, d.NewVersion)
			}
			if d.NewVersion && !strings.Contains(out, `name="resource" value="link:`+gateLinkID+`"`) {
				t.Errorf("%s lang=%s: the form posts no link:<id>:\n%s", class, lang, out)
			}
			if strings.Contains(out, "http") {
				t.Errorf("%s lang=%s: an address in the card:\n%s", class, lang, out)
			}
		}
	}
}

// A link's Download asks its source for a byte and skips the warm-up: no
// swarm, no stats, no warmup range.
func TestLinkDownloadSkipsTheWarmUp(t *testing.T) {
	var prechecks, stats, warmups atomic.Int32
	thp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Has("stats"):
			stats.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case q.Has("warmup"):
			warmups.Add(1)
			w.WriteHeader(http.StatusNotFound)
		case r.Header.Get("Range") == "bytes=0-0":
			prechecks.Add(1)
			w.WriteHeader(http.StatusPartialContent)
		default:
			t.Errorf("unexpected %v %v", r.Method, r.URL)
		}
	}))
	defer thp.Close()
	export := fmt.Sprintf(`{"source":{"id":"i1","name":"b.mp4","path":"/b.mp4","type":"file","size":734003200,"media_format":"video"},`+
		`"exports":{"download":{"url":"%[1]s/link/%[2]s/b.mp4?token=t"},"torrent_client_stat":{"url":"%[1]s/link/%[2]s/b.mp4?stats=true"}}}`, thp.URL, gateLinkID)
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/resource/" + gateLinkID + "/export/i1":
			_, _ = w.Write([]byte(export))
		case "/resource/" + gateLinkID:
			_, _ = w.Write([]byte(`{"id":"` + gateLinkID + `","name":"b.mp4","size":734003200,"files_count":1,"private":false}`))
		default:
			t.Errorf("unexpected rest-api %v %v", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer rest.Close()
	ru, _ := url.Parse(rest.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	// Every flag that decides where a request goes is given: they read the
	// environment on Apply.
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + ru.Hostname(), "--webtor-rest-api-port=" + ru.Port(),
		"--use-internal-torrent-http-proxy=false", "--webtor-secret=test", "--webtor-key=k", "--rapidapi-host=", "--rapidapi-key="}); err != nil {
		t.Fatal(err)
	}
	loc := i18n.New(os.DirFS("../../locales"))
	dir := t.TempDir()
	p := filepath.Join(dir, "templates/views/action/download_file.html")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{{ define "main" }}download{{ end }}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	s := &ActionScript{
		api:    api.New(cli.NewContext(cli.NewApp(), fs, nil), http.DefaultClient),
		tb:     tpl.NewManager[*web.Context](multitemplate.NewRenderer()).MustRegisterViews("action/*"),
		c:      &web.Context{Lang: "en", ApiClaims: &api.Claims{}},
		i18n:   loc,
		warmup: WarmupSettings{TimeoutMin: 1},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	j := job.New(ctx, "t", "test", nil, &job.NilStorage{}, false, nil)
	if err := s.download(ctx, j, s.c, gateLinkID, "i1"); err != nil {
		t.Fatalf("download: %v", err)
	}
	if prechecks.Load() != 1 || stats.Load() != 0 || warmups.Load() != 0 {
		t.Errorf("prechecks %d, stats %d, warmup %d; want 1, 0, 0", prechecks.Load(), stats.Load(), warmups.Load())
	}
}

// The pre-check comes before anything that waits on the file: the warm-up,
// the probe. streamContent is not testable without the whole stream start,
// so this reads the order off the source; and a link's stream takes the
// cached branch of the plan's gate.
func TestLinkGateComesFirst(t *testing.T) {
	funcs := map[string]*ast.FuncDecl{}
	for _, file := range []string{"action.go", "file_info.go"} {
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				funcs[fn.Name.Name] = fn
			}
		}
	}
	// first is where fn first calls name (a method or a function); 0 if it
	// never does. Inspect walks the body in source order.
	first := func(fn, name string) token.Pos {
		var at token.Pos
		ast.Inspect(funcs[fn].Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && at == 0 {
				switch f := c.Fun.(type) {
				case *ast.SelectorExpr:
					if f.Sel.Name == name {
						at = c.Pos()
					}
				case *ast.Ident:
					if f.Name == name {
						at = c.Pos()
					}
				}
			}
			return at == 0
		})
		return at
	}
	for _, c := range []struct{ fn, before string }{
		{"streamContent", "warmUp"},
		{"streamContent", "GetMediaProbe"},
		{"download", "warmUp"},
		{"fileInfo", "GetMediaProbeRaw"},
	} {
		gate, other := first(c.fn, "linkGate"), first(c.fn, c.before)
		if gate == 0 || other == 0 || gate > other {
			t.Errorf("%s: linkGate at %d, %s at %d; want the gate first", c.fn, gate, c.before, other)
		}
	}
	named := false
	ast.Inspect(funcs["streamContent"].Body, func(n ast.Node) bool {
		a, ok := n.(*ast.AssignStmt)
		if !ok || a.Tok != token.DEFINE || len(a.Lhs) != 1 {
			return true
		}
		if id, ok := a.Lhs[0].(*ast.Ident); ok && id.Name == "effectiveCache" {
			ast.Inspect(a.Rhs[0], func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "isLink" {
					named = true
				}
				return true
			})
		}
		return true
	})
	if !named {
		t.Error("effectiveCache := does not read isLink: a link's stream would wait for a warm-up")
	}
}
