package resource

import (
	"bytes"
	"html"
	"html/template"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	w "github.com/webtor-io/web-ui/services/web"
)

// The Save to Vault modal says what the click commits to before it, and a
// frozen pledge says when it can be removed instead of offering a Remove the
// server is certain to refuse. A paying user pledged 103.50 VP 2.7 s after
// opening the modal, and later met "come back later when the freeze period
// expires" seven times, with no time, before asking support how long it is
// (2026-10-26).

func vaultModal(t *testing.T) *template.Template {
	t.Helper()
	tpl, err := template.New("pledge-modal.html").Funcs(intentFuncs(t)).ParseFiles(
		"../../templates/partials/vault/pledge-modal.html",
		"../../templates/partials/vault/pledge-modal/add.html",
		"../../templates/partials/vault/pledge-modal/add/success.html",
		"../../templates/partials/vault/pledge-modal/remove.html",
		"../../templates/partials/vault/pledge-modal/freeze-note.html",
		"../../templates/partials/vault/pledge-modal/reward.html",
		"../../templates/partials/vault/pledge-modal/card.html",
		"../../templates/partials/vault/reward-state.html",
		"../../templates/partials/vault/cta.html",
		"../../templates/partials/icons.html",
	)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return tpl
}

// renderModal is the control group's window.
func renderModal(t *testing.T, tpl *template.Template, lang string, d *GetData) string {
	t.Helper()
	return renderWindow(t, tpl, lang, nextstep.ArmControl, nil, d)
}

// renderWindow is the window of a viewer with these claims, nil without any.
func renderWindow(t *testing.T, tpl *template.Template, lang, arm string, c *claims.Data, d *GetData) string {
	t.Helper()
	var b bytes.Buffer
	// The page's context, as get.html passes it: its data is the page's.
	ctx := &w.Context{Lang: lang, Arm: arm, Claims: c, Path: "/" + intentHash, CSRF: "tok", Data: d}
	if err := tpl.ExecuteTemplate(&b, "vault/pledge-modal", &w.CtxData{Ctx: ctx, Data: d}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return b.String()
}

func f64(v float64) *float64 { return &v }

const nb = "\u00a0"

const (
	freezeNote   = "data-vault-freeze-note"
	storeForm    = `action="/vault/add"`
	removeAsk    = `name="pledge-remove-form"`
	removeForm   = `action="/vault/remove"`
	frozenLeft   = 13*time.Hour + 20*time.Minute
	freezePeriod = 24 * time.Hour
)

func addForm(available *float64) *VaultPledgeAddForm {
	return &VaultPledgeAddForm{Available: available, Total: f64(250), Required: 103.5, TorrentSizeGB: 103.5,
		ResourceID: intentHash, FreezePeriod: freezePeriod}
}

// S1: the line is there wherever the Store button is -- above it, after
// "What is Vault?" -- with the VP the pledge takes and the configured
// freeze; without the amount for unlimited points; gone with the button
// when the points do not cover the torrent, and gone when no freeze is
// configured (it would say "frozen for 1 min").
func TestVaultConfirmSaysTheFreezeBeforeTheClick(t *testing.T) {
	tpl := vaultModal(t)
	limited := "Saving freezes 103.50" + nb + "VP for 24" + nb + "h. After that you can remove the pledge at any time, and the points return to your balance."
	unlimited := "Once saved, the pledge is frozen for 24" + nb + "h. After that you can remove it at any time."

	enough := addForm(f64(250))
	out := renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: enough})
	note, store, whatIs := strings.Index(out, limited), strings.Index(out, storeForm), strings.Index(out, "/instructions/vault")
	if note < 0 || store < 0 {
		t.Fatalf("enough points: note at %d, Store at %d; want both:\n%s", note, store, out)
	}
	if !(whatIs < note && note < store) {
		t.Errorf("the note is not between What is Vault? and the Store button: %d, %d, %d", whatIs, note, store)
	}

	out = renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: addForm(nil)})
	if !strings.Contains(out, unlimited) || !strings.Contains(out, storeForm) || strings.Contains(out, "103.50"+nb+"VP") {
		t.Errorf("unlimited points: want the note without an amount and the Store button:\n%s", out)
	}

	out = renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: addForm(f64(50))})
	if strings.Contains(out, freezeNote) || strings.Contains(out, storeForm) {
		t.Errorf("not enough points: no Store button, so nothing to commit to; got a note or a button:\n%s", out)
	}

	none := addForm(f64(250))
	none.FreezePeriod = 0
	out = renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: none})
	if strings.Contains(out, freezeNote) || !strings.Contains(out, storeForm) {
		t.Errorf("no freeze configured: want the Store button and no note:\n%s", out)
	}
}

// S2, S3: the viewer's frozen pledge -- just saved, already saved, or the
// remove dialog opened from a page that offered Remove before -- says the
// time left and the rule, and offers no Remove; once the freeze is over,
// Remove is offered as before.
func TestVaultFrozenPledgeSaysWhenRemoveWorks(t *testing.T) {
	tpl := vaultModal(t)
	want := "This pledge is frozen for another 13" + nb + "h" + nb + "20" + nb + "min. Every pledge stays frozen for 24" + nb + "h after it is made. After that you can remove it here."

	for name, f := range map[string]*VaultPledgeAddForm{
		"just saved":    {Status: "success", FrozenFor: frozenLeft, FreezePeriod: freezePeriod, Funded: true},
		"already saved": {FrozenFor: frozenLeft, FreezePeriod: freezePeriod, Funded: true},
		"vaulted":       {FrozenFor: frozenLeft, FreezePeriod: freezePeriod, Funded: true, Vaulted: true},
	} {
		out := renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: f})
		if !strings.Contains(out, want) {
			t.Errorf("%s, frozen: no time left:\n%s", name, out)
		}
		if strings.Contains(out, removeAsk) {
			t.Errorf("%s, frozen: Remove Pledge is offered, and would be refused", name)
		}
		if !strings.Contains(out, `data-umami-event="vault-pledge-confirmed"`) {
			t.Errorf("%s, frozen: no Got it", name)
		}
	}

	out := renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, FreezePeriod: freezePeriod}})
	if !strings.Contains(out, removeAsk) || strings.Contains(out, freezeNote) {
		t.Errorf("saved, not frozen: want Remove Pledge and no note:\n%s", out)
	}

	out = renderModal(t, tpl, "en", &GetData{VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: intentHash, FrozenFor: frozenLeft, FreezePeriod: freezePeriod}})
	if !strings.Contains(out, want) || strings.Contains(out, removeForm) {
		t.Errorf("remove dialog, frozen: want the time left and no Remove:\n%s", out)
	}
	if strings.Contains(out, "come back later") {
		t.Error("remove dialog, frozen: the old vague text is still there")
	}
	out = renderModal(t, tpl, "en", &GetData{VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: intentHash, FreezePeriod: freezePeriod}})
	if !strings.Contains(out, removeForm) || strings.Contains(out, freezeNote) {
		t.Errorf("remove dialog, not frozen: want the Remove form and no note:\n%s", out)
	}
}

// Just after the click the time left rounds up to the whole period, and the
// line read "frozen for another 24 h. Every pledge stays frozen for 24 h":
// then it says the period once, the short line -- in the saved view and in
// the remove dialog alike.
func TestVaultJustFrozenPledgeSaysThePeriodOnce(t *testing.T) {
	tpl := vaultModal(t)
	short := "Once saved, the pledge is frozen for 24" + nb + "h. After that you can remove it at any time."
	justNow := freezePeriod - 300*time.Millisecond
	for name, d := range map[string]*GetData{
		"just saved": {VaultPledgeAddForm: &VaultPledgeAddForm{Status: "success", FrozenFor: justNow, FreezePeriod: freezePeriod, Funded: true}},
		"remove":     {VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: intentHash, FrozenFor: justNow, FreezePeriod: freezePeriod}},
	} {
		out := renderModal(t, tpl, "en", d)
		if !strings.Contains(out, short) || strings.Count(out, "24"+nb+"h") != 1 {
			t.Errorf("%s, in the first minute: want the period once, in %q:\n%s", name, short, out)
		}
		if strings.Contains(out, removeAsk) || strings.Contains(out, removeForm) {
			t.Errorf("%s, in the first minute: Remove is offered, and would be refused", name)
		}
	}
}

// Every locale fills both lines' placeholders with its own durations: no
// "<no value>", no raw key, no English unit in a translated page, and no
// double stop where a dotted unit ends a sentence ("24 Std..").
func TestVaultFreezeLinesInEveryLocale(t *testing.T) {
	tpl := vaultModal(t)
	wh := &w.Helper{}
	for _, lang := range allLangs {
		left, period := wh.Duration(lang, frozenLeft), wh.Duration(lang, freezePeriod)
		for name, d := range map[string]*GetData{
			"confirm":   {VaultPledgeAddForm: addForm(f64(250))},
			"unlimited": {VaultPledgeAddForm: addForm(nil)},
			"saved":     {VaultPledgeAddForm: &VaultPledgeAddForm{FrozenFor: frozenLeft, FreezePeriod: freezePeriod, Funded: true}},
			"remove":    {VaultPledgeRemoveForm: &VaultPledgeRemoveForm{FrozenFor: frozenLeft, FreezePeriod: freezePeriod}},
		} {
			out := renderModal(t, tpl, lang, d)
			i := strings.Index(out, freezeNote)
			if i < 0 {
				t.Errorf("%s %s: no note", lang, name)
				continue
			}
			line := out[i : strings.Index(out[i:], "</p>")+i]
			line = line[strings.Index(line, "<span>"):]
			for _, bad := range []string{"<no value>", "vault.", "{{", ".."} {
				if strings.Contains(line, bad) {
					t.Errorf("%s %s: %q in %q", lang, name, bad, line)
				}
			}
			if !strings.Contains(line, period) {
				t.Errorf("%s %s: the period %q is not in %q", lang, name, period, line)
			}
			if (name == "saved" || name == "remove") && !strings.Contains(line, left) {
				t.Errorf("%s %s: the time left %q is not in %q", lang, name, left, line)
			}
			if name == "confirm" && !strings.Contains(line, "103.50"+nb+"VP") {
				t.Errorf("%s %s: the amount is not in %q", lang, name, line)
			}
		}
	}
}

// A private torrent's Save to Vault: the Store button comes with the warning
// and nothing is counted (S29). A pledge refused for want of the user's own
// record counts that refusal after the redirect. A public torrent gets none
// of it.
func TestPledgeModalPrivate(t *testing.T) {
	tpl := vaultModal(t)
	warning := html.EscapeString("Saving downloads the whole torrent under your tracker account, and Webtor doesn't check your tracker's hit-and-run rules.")
	closed := html.EscapeString("This isn't available for private torrents on this server.")
	noRecord := html.EscapeString("To save this private torrent to Vault, first upload your own .torrent file of it from your tracker.")
	const refused = `data-umami-impression="vault-private-refused-shown"`

	open := addForm(f64(250))
	open.Private = true
	out := renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: open})
	if !strings.Contains(out, warning) || !strings.Contains(out, storeForm) {
		t.Errorf("open: want the warning and the Store button:\n%s", out)
	}
	if strings.Contains(out, closed) || strings.Contains(out, refused) || strings.Contains(out, "vault-private-warning-shown") {
		t.Errorf("open: no refusal and no warning event (S29):\n%s", out)
	}

	out = renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{
		Status: "error", ErrKey: "error.vault_private_no_record", Private: true, ResourceID: intentHash}})
	if !strings.Contains(out, noRecord) || !strings.Contains(out, refused+` data-umami-impression-code="private_torrent" data-umami-impression-reason="no_record"`) {
		t.Errorf("no record: want its text and its refusal event:\n%s", out)
	}

	out = renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: addForm(f64(250))})
	if strings.Contains(out, warning) || strings.Contains(out, closed) || strings.Contains(out, refused) || !strings.Contains(out, storeForm) {
		t.Errorf("public: want the Store button and nothing private:\n%s", out)
	}
}

const pledgeUpload = "9c5db5752b7c0123456789abcdef0123456789ab"

// uploadNotice is vault.uploadNotice in English, as the page escapes it.
var uploadNotice = html.EscapeString("Once saved, files can no longer be added or deleted. To get the VP back, delete them with “Delete all”.")

func uploadAddForm(available *float64) *VaultPledgeAddForm {
	f := addForm(available)
	f.ResourceID = pledgeUpload
	return f
}

type modalCase struct {
	name    string
	d       *GetData
	has     []string
	hasNot  []string
	ordered [2]string // the first comes before the second, when set
}

func checkModal(t *testing.T, tpl *template.Template, cases []modalCase) {
	t.Helper()
	for _, c := range cases {
		out := renderModal(t, tpl, "en", c.d)
		for _, s := range c.has {
			if !strings.Contains(out, s) {
				t.Errorf("%s: no %q:\n%s", c.name, s, out)
			}
		}
		for _, s := range c.hasNot {
			if strings.Contains(out, s) {
				t.Errorf("%s: %q is there:\n%s", c.name, s, out)
			}
		}
		if c.ordered[0] != "" {
			if a, b := strings.Index(out, c.ordered[0]), strings.Index(out, c.ordered[1]); a < 0 || b < 0 || a > b {
				t.Errorf("%s: %q is not before %q", c.name, c.ordered[0], c.ordered[1])
			}
		}
	}
}

// An upload's pledge cannot be removed: the modal says so where the freeze
// would be said, offers no Remove, before or after the click, and the remove
// dialog shows the same words instead of its form. A torrent's modal is as
// before.
func TestUploadPledgeModalHasNoRemove(t *testing.T) {
	const frozenAgain = "frozen for another"
	unlimited, noFreeze := uploadAddForm(nil), uploadAddForm(f64(250))
	noFreeze.FreezePeriod = 0
	checkModal(t, vaultModal(t), []modalCase{
		{"enough points", &GetData{VaultPledgeAddForm: uploadAddForm(f64(250))},
			[]string{uploadNotice, storeForm}, []string{"Saving freezes", "the pledge is frozen for"}, [2]string{uploadNotice, storeForm}},
		{"unlimited points", &GetData{VaultPledgeAddForm: unlimited}, []string{uploadNotice, storeForm}, []string{"the pledge is frozen for"}, [2]string{}},
		{"no freeze", &GetData{VaultPledgeAddForm: noFreeze}, []string{uploadNotice, storeForm}, nil, [2]string{}},
		{"not enough points", &GetData{VaultPledgeAddForm: uploadAddForm(f64(50))}, nil, []string{uploadNotice, storeForm}, [2]string{}},
		{"saved", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, ResourceID: pledgeUpload, FreezePeriod: freezePeriod}},
			[]string{uploadNotice}, []string{removeAsk}, [2]string{}},
		{"saved, frozen", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, ResourceID: pledgeUpload, FreezePeriod: freezePeriod, FrozenFor: frozenLeft}},
			[]string{uploadNotice}, []string{removeAsk, frozenAgain}, [2]string{}},
		{"remove dialog", &GetData{VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: pledgeUpload, FreezePeriod: freezePeriod}},
			[]string{uploadNotice}, []string{removeForm}, [2]string{}},
		{"remove dialog, frozen", &GetData{VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: pledgeUpload, FreezePeriod: freezePeriod, FrozenFor: frozenLeft}},
			[]string{uploadNotice}, []string{removeForm, frozenAgain}, [2]string{}},
		{"removal refused", &GetData{VaultPledgeRemoveForm: &VaultPledgeRemoveForm{ResourceID: pledgeUpload, Status: "error", ErrKey: "vault.uploadNotice"}},
			[]string{uploadNotice}, []string{removeForm}, [2]string{}},
		{"a torrent, saved", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, ResourceID: intentHash, FreezePeriod: freezePeriod}},
			[]string{removeAsk}, []string{uploadNotice}, [2]string{}},
	})
}

// An upload with no finished file has nothing to save: the modal says so
// instead of the Store button. One with an unfinished part is saved with a
// warning above the button that the part will be lost -- only where the
// button is. A torrent never gets either.
func TestUploadPledgeModalUnfinished(t *testing.T) {
	const (
		empty      = "No file has finished uploading yet: there is nothing to save."
		unfinished = "Not every file has finished uploading. Only the finished files will be saved"
	)
	withState := func(f *VaultPledgeAddForm, empty, incomplete bool) *VaultPledgeAddForm {
		f.UploadEmpty, f.UploadIncomplete = empty, incomplete
		return f
	}
	tpl := vaultModal(t)
	checkModal(t, tpl, []modalCase{
		{"no file finished", &GetData{VaultPledgeAddForm: withState(uploadAddForm(f64(250)), true, false)},
			[]string{empty}, []string{storeForm, uploadNotice, unfinished}, [2]string{}},
		{"a part unfinished", &GetData{VaultPledgeAddForm: withState(uploadAddForm(f64(250)), false, true)},
			[]string{unfinished, uploadNotice, storeForm}, []string{empty}, [2]string{unfinished, storeForm}},
		{"a part unfinished, not enough points", &GetData{VaultPledgeAddForm: withState(uploadAddForm(f64(50)), false, true)},
			nil, []string{unfinished, storeForm}, [2]string{}},
		{"all finished", &GetData{VaultPledgeAddForm: uploadAddForm(f64(250))},
			[]string{uploadNotice, storeForm}, []string{empty, unfinished}, [2]string{}},
		{"saved", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Funded: true, ResourceID: pledgeUpload, UploadEmpty: true}},
			[]string{uploadNotice}, []string{empty}, [2]string{}},
	})

	out := renderModal(t, tpl, "en", &GetData{VaultPledgeAddForm: &VaultPledgeAddForm{Status: "error", ErrKey: "vault.uploadEmpty", ResourceID: pledgeUpload, UploadEmpty: true}})
	if n := strings.Count(out, empty); n != 1 || strings.Contains(out, storeForm) {
		t.Errorf("refused, no file finished: the text %d times, want once in the error, and no Store button:\n%s", n, out)
	}
}

// The pledge modal of a link says what its Vault copy is (url-import Э3);
// a torrent's does not.
func TestPledgeModalSaysWhatALinkCopyIs(t *testing.T) {
	tpl := vaultModal(t)
	say := template.HTMLEscapeString(intentFuncs(t)["t"].(func(string, string) string)("ru", "link.vaultPledge"))
	f := addForm(f64(250))
	f.ResourceID = linkPageID
	if out := renderModal(t, tpl, "ru", &GetData{VaultPledgeAddForm: f}); !strings.Contains(out, say) {
		t.Error("a link's modal lacks link.vaultPledge")
	}
	f.ResourceID = intentHash
	if out := renderModal(t, tpl, "ru", &GetData{VaultPledgeAddForm: f}); strings.Contains(out, say) {
		t.Error("a torrent's modal says link.vaultPledge")
	}
}
