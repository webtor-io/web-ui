package scripts

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-contrib/multitemplate"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/job"
	tpl "github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
)

// noPeersFromRun runs s and returns the no-seeders cards it drew, from a
// template with body in place of the real one.
func noPeersFromRun(t *testing.T, body string, s *ErrorWrapperScript) (cards []string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "templates/views/action/errors/no_peers.html")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{{ define "main" }}`+body+`{{ end }}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	s.tb = tpl.NewManager[*web.Context](multitemplate.NewRenderer()).MustRegisterViews("action/**/*")
	j := job.New(context.Background(), "t", "test", nil, &job.NilStorage{}, false, nil)
	o := j.ObserveLog()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for l := range o.C {
			if l.Level == job.Custom && l.Template == "action/errors/no_peers" {
				cards = append(cards, l.Body)
			}
		}
	}()
	err := s.Run(context.Background(), j)
	o.Close()
	<-done
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return cards
}

// The run itself fills Own from the seeder's reason and the user's claims
// (Р14): a refused key, for a user with a uid, draws the own-key card.
func TestNoPeersOwnKeyFromTheRun(t *testing.T) {
	cards := noPeersFromRun(t, `own={{ .Data.Own }} days={{ .Data.VaultTryDays }}`, &ErrorWrapperScript{
		Script: job.NewScript(func(*job.Job) error { return &NoPeersError{Reason: "refused"} }),
		c:      &web.Context{Lang: "en", ApiClaims: &api.Claims{Uid: "76543210fedcba9876543210fedcba9876543210"}},
		action: "stream-video",

		vaultTryDays: 7,
	})
	if len(cards) != 1 || cards[0] != "own=true days=7" {
		t.Errorf("no-peers card %q, want one with own=true days=7", cards)
	}
}
