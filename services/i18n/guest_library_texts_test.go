package i18n

import (
	"os"
	"strings"
	"testing"
)

func TestGuestLibraryTexts(t *testing.T) {
	h := NewHelper(New(os.DirFS("../../locales")))
	for _, c := range []struct {
		lang, key string
		n         int
		want      string
	}{
		{"ru", "guestLibrary.banner.title", 1, "1 торрент есть только в этом браузере"},
		{"ru", "guestLibrary.banner.title", 3, "3 торрента есть только в этом браузере"},
		{"ru", "guestLibrary.banner.title", 5, "5 торрентов есть только в этом браузере"},
		{"en", "guestLibrary.banner.title", 1, "1 torrent is only in this browser"},
		{"en", "guestLibrary.banner.title", 2, "2 torrents are only in this browser"},
		{"ru", "guestLibrary.merged", 21, "Готово: 21 торрент из этого браузера теперь в вашем аккаунте — вместе с местом, где вы остановились."},
	} {
		if got := h.Tn(c.lang, c.key, c.n); got != c.want {
			t.Errorf("%s %s %d: %q", c.lang, c.key, c.n, got)
		}
	}
	for _, lang := range SupportedLangs {
		for _, k := range []string{"guestLibrary.banner.text", "guestLibrary.banner.compact"} {
			if got := h.T(lang, k); got == "" || got == k {
				t.Errorf("%s: %s does not resolve", lang, k)
			}
		}
		for _, k := range []string{"guestLibrary.banner.title", "guestLibrary.merged", "guestLibrary.signInMoves"} {
			if got := h.Tn(lang, k, 2); !strings.Contains(got, "2") {
				t.Errorf("%s: %s has no count: %q", lang, k, got)
			}
		}
	}
}
