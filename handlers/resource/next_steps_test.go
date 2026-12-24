package resource

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	proto "github.com/webtor-io/claims-provider/proto"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/guestlib"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/onboarding"
)

func mainKey(n onboarding.NextSteps) onboarding.StepKey {
	if n.Main == nil {
		return ""
	}
	return n.Main.Key
}

// A guest: Next answers without reading anything.
func TestNextStepsFollowTheSwitches(t *testing.T) {
	s := &Handler{ob: onboarding.New(nil, false, nil, true)}
	for _, c := range []struct {
		name      string
		ns        nextstep.Switches
		inLibrary bool
		dl, ve    onboarding.StepKey // "" — no card
	}{
		{"download", nextstep.Switches{Download: true}, false, onboarding.StepSave, ""},
		{"download, saved", nextstep.Switches{Download: true}, true, onboarding.StepSignIn, ""},
		{"video end", nextstep.Switches{VideoEnd: true}, false, "", onboarding.StepSave},
		{"off", nextstep.Switches{}, false, "", ""},
	} {
		s.ns = &c.ns
		d := intentPage("", false)
		d.Resource.InLibrary = c.inLibrary
		s.nextSteps(context.Background(), &auth.User{}, nil, d)
		if dl, ve := mainKey(d.NextDownload), mainKey(d.NextVideoEnd); dl != c.dl || ve != c.ve {
			t.Errorf("%s: download %q, video end %q, want %q, %q", c.name, dl, ve, c.dl, c.ve)
		}
		if (d.Watch != nil) != c.ns.Download {
			t.Errorf("%s: watch %+v", c.name, d.Watch)
		}
	}
}

// The page asks once it knows whether the torrent is saved, for a guest too:
// their library is read after the database's part of the page.
func TestPageAsksNextAfterTheGuestLibrary(t *testing.T) {
	restAPI, answer := privateRestAPI(t, linkPageID)
	answer(http.StatusOK, `{"id":"`+linkPageID+`","name":"b.mp4","multi_file":false,`+
		`"file":{"id":"i1","name":"b.mp4","path":"/b.mp4","type":"file","media_format":"video"}}`)
	mr := miniredis.RunT(t)
	g := guestlib.NewForTest(redis.NewClient(&redis.Options{Addr: mr.Addr()}), true)
	if _, err := g.Add(context.Background(), "sid-saved", linkPageID); err != nil {
		t.Fatal(err)
	}
	r := newResourceRouterGuest(t, restAPI, nil, nil, &cs.PG{}, nil, nil, g, "--next-step-download", "--next-step-video-end")
	for sid, want := range map[string]string{
		"sid-new":   "[download=save][videoend=save]",
		"sid-saved": "[download=sign-in][videoend=sign-in]",
	} {
		req := httptest.NewRequest(http.MethodGet, "/"+linkPageID, nil)
		req = req.WithContext(context.WithValue(req.Context(), session.Session{}, &session.Session{ID: sid}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %q, want %s", sid, rec.Code, rec.Body.String(), want)
		}
	}
}

func TestNextStepsAFailedReadLeavesNoCard(t *testing.T) {
	db := pgtest.Start(t)
	s := &Handler{
		ob: onboarding.New(pgtest.CS(t, db), false, nil, false),
		ns: &nextstep.Switches{Download: true},
	}
	u := &auth.User{ID: uuid.NewV4(), Email: "next-fail@example.com"}
	paid := &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Id: 2}}}

	// The control: the read works through the service's pool.
	d := intentPage("", false)
	s.nextSteps(context.Background(), u, paid, d)
	if mainKey(d.NextDownload) != onboarding.StepSave || len(d.NextDownload.Quiet) != 1 {
		t.Fatalf("before the failure: %+v", d.NextDownload)
	}

	if _, err := db.Exec(`ALTER TABLE access_token RENAME TO access_token_away`); err != nil {
		t.Fatal(err)
	}
	level := log.GetLevel()
	log.SetLevel(log.DebugLevel)
	defer log.SetLevel(level)
	hook := logtest.NewGlobal()
	defer hook.Reset()

	d = intentPage("", false)
	s.nextSteps(context.Background(), u, paid, d)
	// Not even "save", which needs no read.
	if d.NextDownload.Main != nil || len(d.NextDownload.Quiet) != 0 {
		t.Errorf("after a failed read: %+v", d.NextDownload)
	}
	e := hook.AllEntries()
	if len(e) != 1 || e[0].Level != log.DebugLevel || e[0].Message != "failed to resolve next steps" {
		t.Fatalf("log: %+v", e)
	}
	line, err := e[0].String()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(line, "access_token") || strings.Contains(line, u.Email) || strings.Contains(line, u.ID.String()) {
		t.Errorf("log line: %s", line)
	}
}
