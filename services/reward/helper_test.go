package reward

import (
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	cs "github.com/webtor-io/common-services"

	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// What the pages say of a title to try, and to whom. The control group is not
// told, and nothing is read for it: with the table gone a read leaves a warning.
func TestStremioTitleHelper(t *testing.T) {
	db := pgtest.Start(t)
	h := NewHelper(newOpen(t, db))
	const day = 24 * time.Hour
	fresh, running, spent := addUser(t, db, "fresh@example.com"), addUser(t, db, "running@example.com"), addUser(t, db, "spent@example.com")
	add(t, db, running, running.Email, chosen("tt1", 10*time.Minute, day))
	add(t, db, spent, spent.Email, chosen("tt1", 5*day, -time.Hour))
	state := func(u *auth.User, d *claims.Data, arm string) State {
		if got := h.StremioTitle(u, d, arm); got != nil {
			return got.State
		}
		return ""
	}
	for _, c := range []struct {
		name string
		u    *auth.User
		d    *claims.Data
		want State // "" for nothing to say
	}{
		{"a guest", &auth.User{}, titles(1), StateAvailable},
		{"nothing chosen", fresh, titles(1), StateAvailable},
		{"running", running, titles(1), StateActive},
		{"over", spent, titles(1), StateUsed},
		{"no terms", fresh, noTerms, ""},
		{"on a plan", running, paid, ""},
		{"no claims", fresh, nil, ""},
	} {
		if got := state(c.u, c.d, nextstep.ArmTreatment); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if got := state(c.u, c.d, nextstep.ArmControl); got != "" {
			t.Errorf("%s, control: %q", c.name, got)
		}
	}
	if got := NewHelper(newService(t, open, &cs.PG{}, promo(7), true)).StremioTitle(fresh, titles(1), nextstep.ArmTreatment); got != nil {
		t.Errorf("no database: %+v", got.Status)
	}

	exec(t, db, `ALTER TABLE reward RENAME TO gone`)
	hook := logtest.NewGlobal()
	defer hook.Reset()
	for arm, warnings := range map[string]int{nextstep.ArmControl: 0, nextstep.ArmTreatment: 1} {
		hook.Reset()
		if got := state(fresh, titles(1), arm); got != "" {
			t.Errorf("a failed read, %s: %q", arm, got)
		}
		if es := hook.AllEntries(); len(es) != warnings || warnings > 0 && es[0].Level != log.WarnLevel {
			t.Errorf("a failed read, %s: %d log lines, want %d", arm, len(es), warnings)
		}
	}
}
