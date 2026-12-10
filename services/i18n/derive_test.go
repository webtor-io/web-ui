package i18n

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

// Derive copies a prefix of keys to a page's own prefix in every language,
// rendered with the page's data, or refuses and leaves the bundle as it was.
func TestDerive(t *testing.T) {
	oldLangs, oldGlobal := SupportedLangs, globalService
	t.Cleanup(func() { SupportedLangs, globalService = oldLangs, oldGlobal })
	svc := New(os.DirFS("../../locales"))
	h := NewHelper(svc)

	if err := svc.Derive("footer", "derivedFooter", map[string]any{"Year": 2026}); err != nil {
		t.Fatalf("Derive footer: %v", err)
	}
	if got := h.T("ru", "derivedFooter.copyright"); !strings.Contains(got, "2026") || strings.Contains(got, "{{") {
		t.Errorf("ru derivedFooter.copyright = %q, want the year rendered", got)
	}
	if got, want := h.T("zh", "derivedFooter.tools"), h.T("zh", "footer.tools"); got != want || got == "derivedFooter.tools" {
		t.Errorf("zh derivedFooter.tools = %q, want %q", got, want)
	}
	if got := h.T("en", "derivedFooter.@tools"); got != "derivedFooter.@tools" {
		t.Errorf("en derivedFooter.@tools = %q, want the raw key", got)
	}

	err := svc.Derive("footer", "x", map[string]any{})
	if err == nil {
		t.Fatal("Derive with no Year: nil")
	}
	if !strings.Contains(err.Error(), "<no value>") {
		t.Errorf("Derive with no Year: %v, want it to name <no value>", err)
	}
	if got := h.T("en", "x.about"); got != "x.about" {
		t.Errorf("a refused Derive added x.about = %q", got)
	}
	// A value with braces would be parsed as a template on the next lookup.
	if err := svc.Derive("footer", "w", map[string]any{"Year": "{{.Y}}"}); err == nil {
		t.Error("Derive with {{ in the data: nil")
	}

	if err := svc.Derive("no.such.prefix", "y", nil); err == nil {
		t.Error("Derive of an empty prefix: nil")
	}
	// A prefix is whole segments: "foot" is not "footer".
	if err := svc.Derive("foot", "v", map[string]any{"Year": 2026}); err == nil {
		t.Error("Derive of a part of a segment: nil")
	}
	// "@footer.support" is a translator's note, not a message: it does not
	// render, so it is never copied.
	if err := svc.Derive("@footer", "z", nil); err == nil {
		t.Error("Derive of the @ notes: nil")
	}
}

// A template that does not render would otherwise come out as its own key.
func TestDeriveRefusesATemplateThatDoesNotRender(t *testing.T) {
	oldLangs, oldGlobal := SupportedLangs, globalService
	t.Cleanup(func() { SupportedLangs, globalService = oldLangs, oldGlobal })
	svc := New(fstest.MapFS{"en.json": {Data: []byte(`{"p.a": "{{.X"}`)}})
	if err := svc.Derive("p", "q", map[string]any{"X": "x"}); err == nil {
		t.Fatalf("Derive of a broken template: nil, q.a = %q", NewHelper(svc).T("en", "q.a"))
	}
}
