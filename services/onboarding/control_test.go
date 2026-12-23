package onboarding

import (
	"bytes"
	"encoding/json"
	"html/template"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
)

// Some visitors are a control group for the new "What's next" design and
// must keep today's checklist exactly. The files in testdata were written once
// from the code as it was before that design existed. Never regenerate them: a
// diff here is a change the control group would see.

const goldenMissing = "golden missing: restore it from git, never regenerate: %v"

// build's output for every combination of progress, tier, trial and Vault.
func TestControlChecklistIsTodays(t *testing.T) {
	progresses := []struct {
		name                               string
		library, watchlist, vault, stremio bool
	}{
		{name: "fresh"},
		{name: "library", library: true},
		{name: "actionable", library: true, watchlist: true},
		{name: "connected", vault: true, stremio: true},
	}
	got := map[string]*Checklist{}
	for _, pr := range progresses {
		p, now := progress(24*time.Hour, pr.library, pr.watchlist, pr.vault, pr.stremio)
		for tier, paid := range map[string]bool{"free": freeUser, "paid": paidUser} {
			for trial, days := range map[string]int{"trial": trialOn, "notrial": noTrial} {
				for vault, enabled := range map[string]bool{"vault": withVault, "novault": false} {
					got[pr.name+"/"+tier+"/"+trial+"/"+vault] = build(p, enabled, paid, days, nextstep.ArmControl, now)
				}
			}
		}
	}

	const path = "testdata/checklist_today.json"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf(goldenMissing, err)
	}
	var want map[string]*Checklist
	dec := json.NewDecoder(bytes.NewReader(data))
	// A field that is removed or renamed must not pass by being skipped.
	dec.DisallowUnknownFields()
	if err := dec.Decode(&want); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if len(want) != 32 || len(got) != 32 {
		t.Fatalf("expected 32 cases, golden has %d, built %d", len(want), len(got))
	}
	for name, cl := range got {
		w, ok := want[name]
		if !ok {
			t.Errorf("%s: not in the golden", name)
			continue
		}
		// The golden predates the arm; a hidden checklist has none.
		if w != nil {
			w.Arm = nextstep.ArmControl
		}
		if !reflect.DeepEqual(cl, w) {
			g, _ := json.Marshal(cl)
			e, _ := json.Marshal(w)
			t.Errorf("%s: checklist changed\n got: %s\nwant: %s", name, g, e)
		}
	}
}

func renderNavCounter(t *testing.T) string {
	t.Helper()
	h := i18n.NewHelper(i18n.New(os.DirFS("../../locales")))
	tmpl := template.Must(template.New("nav-counter").Funcs(template.FuncMap{
		"tp":       h.Tp,
		"langPath": langPathStub,
	}).Parse(navCounterSnippet(t)))
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, struct {
		Lang       string
		Onboarding *Checklist
	}{"en", &Checklist{Done: 1, Total: 3, Arm: nextstep.ArmControl}}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return buf.String()
}

// The desktop counter lives in nav.html, outside the checklist partial.
func TestControlNavCounterIsTodays(t *testing.T) {
	want, err := os.ReadFile("testdata/nav_counter_today.html")
	if err != nil {
		t.Fatalf(goldenMissing, err)
	}
	got, exp := strings.Join(strings.Fields(renderNavCounter(t)), " "), strings.Join(strings.Fields(string(want)), " ")
	if got != exp {
		t.Errorf("navbar counter changed\n got: %s\nwant: %s", got, exp)
	}
}

// The rendered card and modal. The only difference allowed is the arm attribute
// on the control card, and whitespace.
func TestControlChecklistHTMLIsTodays(t *testing.T) {
	tmpl := newRenderer(t)
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }

	type htmlCase struct {
		file, template     string
		lang               string
		paid               bool
		trialDays          int
		library, connected bool
	}
	// One row done, the rest to do (paid) or partly locked (free).
	var cases []htmlCase
	for _, lang := range []string{"en", "ru"} {
		for tier, paid := range map[string]bool{"free": freeUser, "paid": paidUser} {
			for part, name := range map[string]string{"card": "onboarding_checklist", "modal": "onboarding_checklist/modal"} {
				cases = append(cases, htmlCase{file: lang + "_" + tier + "_" + part, template: name, lang: lang, paid: paid, trialDays: trialOn, library: true})
			}
		}
	}
	cases = append(cases,
		// Vault and Stremio already done.
		htmlCase{file: "en_free_connected_card", template: "onboarding_checklist", lang: "en", paid: freeUser, trialDays: trialOn, connected: true},
		htmlCase{file: "en_paid_connected_card", template: "onboarding_checklist", lang: "en", paid: paidUser, trialDays: trialOn, connected: true},
		// Locked rows without a trial to invite to.
		htmlCase{file: "en_free_notrial_card", template: "onboarding_checklist", lang: "en", paid: freeUser, trialDays: noTrial},
	)

	for _, c := range cases {
		p, now := progress(24*time.Hour, c.library, false, c.connected, c.connected)
		var buf bytes.Buffer
		cl := build(p, withVault, c.paid, c.trialDays, nextstep.ArmControl, now)
		if err := tmpl.ExecuteTemplate(&buf, c.template, &ctxData{Ctx: &ctx{Lang: c.lang}, Data: cl}); err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}

		path := "testdata/checklist_today_" + c.file + ".html"
		want, err := os.ReadFile(path)
		if err != nil {
			t.Errorf(goldenMissing, err)
			continue
		}
		got := normalize(strings.ReplaceAll(buf.String(), ` data-onboarding-arm="control"`, ""))
		exp := normalize(string(want))
		if got != exp {
			i := 0
			for i < len(got) && i < len(exp) && got[i] == exp[i] {
				i++
			}
			from := max(i-80, 0)
			t.Errorf("%s: markup changed at byte %d\n got: …%s\nwant: …%s", path, i,
				got[from:min(i+120, len(got))], exp[from:min(i+120, len(exp))])
		}
	}
}
