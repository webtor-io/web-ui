package template

import (
	"bytes"
	"html/template"
	"strings"
	"testing"
)

// What a guest library keeps, why and for how long: in the privacy policy only
// where guests have one.
func TestPrivacySaysGuestLibrary(t *testing.T) {
	render := func(on bool) string {
		tpl, err := template.New("privacy.html").
			Funcs(template.FuncMap{
				"aiProvider":     func() string { return "" },
				"aiEnabled":      func() bool { return false },
				"linksEnabled":   func() bool { return false },
				"guestLibraryOn": func() bool { return on },
			}).
			ParseFiles("../../templates/views/legal/privacy.html")
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "main", nil); err != nil {
			t.Fatal(err)
		}
		return whitespace.ReplaceAllString(buf.String(), " ")
	}
	on, off := render(true), render(false)
	for _, p := range []string{
		"under your session identifier, so that they are there when you come back. When you sign in from the same browser, they move into the account you sign in to.",
		"to show your saved torrents and resume playback without an account, and to move them into your account when you sign in. Legal basis: contract performance for the feature you use (Art.&nbsp;6(1)(b)).",
		"kept for 30&nbsp;days after you last saved a torrent, watched a video or opened the library without an account, then removed; when you sign in, it is moved into your account and removed from there. You can remove a saved torrent on its page at any time.",
	} {
		if !strings.Contains(on, p) {
			t.Errorf("guest library on: privacy lacks %q", p)
		}
		if strings.Contains(off, p) {
			t.Errorf("guest library off: privacy has %q", p)
		}
	}
	if n := strings.Count(on, ">Guest library</span>"); n != 3 {
		t.Errorf("on: %d entries, want 3", n)
	}
	if strings.Contains(off, "Guest library") {
		t.Error("off: privacy speaks of a guest library")
	}
}
