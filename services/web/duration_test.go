package web

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/services/i18n"
)

// A duration reads in the viewer's language (durafmt, before, said "1 day"
// on the Russian help page) and is rounded up, so the time a freeze is said
// to have left never runs out before the server lets the pledge go. It is
// one unbreakable token: every space below is a no-break one in the result,
// the one between its parts too (a phone broke "13 h / 20 min").
func TestDurationRoundsUpInTheViewersLanguage(t *testing.T) {
	i18n.New(os.DirFS("../../locales"))
	h := &Helper{}
	for _, c := range []struct {
		lang string
		d    time.Duration
		want string
	}{
		{"en", 59 * time.Second, "1 min"},
		{"en", time.Second, "1 min"},
		{"en", 45 * time.Minute, "45 min"},
		{"en", 59*time.Minute + 30*time.Second, "1 h"},
		{"en", 13*time.Hour + 19*time.Minute + 30*time.Second, "13 h 20 min"},
		{"en", 24 * time.Hour, "24 h"},
		{"en", 47*time.Hour + 59*time.Minute + 30*time.Second, "2 d"},
		{"en", 6*24*time.Hour + 22*time.Hour + 10*time.Minute, "6 d 23 h"},
		{"en", 6*24*time.Hour + 23*time.Hour + 30*time.Minute, "7 d"},
		{"ru", 13*time.Hour + 20*time.Minute, "13 ч 20 мин"},
		{"ru", 24 * time.Hour, "24 ч"},
		{"ru", 7 * 24 * time.Hour, "7 дн."},
		{"de", 13*time.Hour + 20*time.Minute, "13 Std. 20 Min."},
		{"tr", 13*time.Hour + 20*time.Minute, "13 sa 20 dk"},
		{"tr", 7 * 24 * time.Hour, "7 gün"},
	} {
		want := strings.ReplaceAll(c.want, " ", "\u00a0")
		if got := h.Duration(c.lang, c.d); got != want {
			t.Errorf("%s %v: %q, want %q", c.lang, c.d, got, want)
		}
	}
}

// A relative time takes the form its count asks for in the viewer's
// language: Russian said "2 часов назад" and "21 минут назад" when every
// count shared one "%v часов назад". A unit's 1 is the same key's "one"
// form, worded as the singular keys it replaced ("1 минуту назад").
func TestTimeAgoTakesTheCountsForm(t *testing.T) {
	i18n.New(os.DirFS("../../locales"))
	h := &Helper{}
	const (
		day   = 24 * time.Hour
		week  = 7 * day
		month = 30 * day
		year  = 365 * day
	)
	for _, c := range []struct {
		lang string
		d    time.Duration
		want string
	}{
		{"ru", 0, "только что"},
		{"ru", time.Minute, "1 минуту назад"},
		{"ru", 2 * time.Minute, "2 минуты назад"},
		{"ru", 5 * time.Minute, "5 минут назад"},
		{"ru", 11 * time.Minute, "11 минут назад"},
		{"ru", 12 * time.Minute, "12 минут назад"},
		{"ru", 21 * time.Minute, "21 минуту назад"},
		{"ru", 22 * time.Minute, "22 минуты назад"},
		{"ru", 25 * time.Minute, "25 минут назад"},
		{"ru", 59 * time.Minute, "59 минут назад"},
		{"ru", time.Hour, "1 час назад"},
		{"ru", 2 * time.Hour, "2 часа назад"},
		{"ru", 5 * time.Hour, "5 часов назад"},
		{"ru", 11 * time.Hour, "11 часов назад"},
		{"ru", 21 * time.Hour, "21 час назад"},
		{"ru", 22 * time.Hour, "22 часа назад"},
		{"ru", day, "1 день назад"},
		{"ru", 2 * day, "2 дня назад"},
		{"ru", 3 * day, "3 дня назад"},
		{"ru", 5 * day, "5 дней назад"},
		{"ru", week, "1 неделю назад"},
		{"ru", 2 * week, "2 недели назад"},
		{"ru", 4 * week, "4 недели назад"},
		{"ru", month, "1 месяц назад"},
		{"ru", 2 * month, "2 месяца назад"},
		{"ru", 5 * month, "5 месяцев назад"},
		{"ru", 11 * month, "11 месяцев назад"},
		{"ru", year, "1 год назад"},
		{"ru", 2 * year, "2 года назад"},
		{"ru", 5 * year, "5 лет назад"},
		{"ru", 21 * year, "21 год назад"},
		{"pl", time.Minute, "1 minutę temu"},
		{"pl", 2 * time.Minute, "2 minuty temu"},
		{"pl", 5 * time.Minute, "5 minut temu"},
		{"pl", 12 * time.Minute, "12 minut temu"},
		{"pl", 21 * time.Minute, "21 minut temu"},
		{"pl", 22 * time.Minute, "22 minuty temu"},
		{"pl", time.Hour, "1 godzinę temu"},
		{"pl", 3 * time.Hour, "3 godziny temu"},
		{"pl", 5 * time.Hour, "5 godzin temu"},
		{"pl", day, "1 dzień temu"},
		{"pl", 2 * day, "2 dni temu"},
		{"pl", week, "1 tydzień temu"},
		{"pl", 2 * week, "2 tygodnie temu"},
		{"pl", month, "1 miesiąc temu"},
		{"pl", 2 * month, "2 miesiące temu"},
		{"pl", 5 * month, "5 miesięcy temu"},
		{"pl", year, "1 rok temu"},
		{"pl", 2 * year, "2 lata temu"},
		{"pl", 5 * year, "5 lat temu"},
		{"pl", 22 * year, "22 lata temu"},
		{"cs", time.Minute, "před 1 minutou"},
		{"cs", 2 * time.Minute, "před 2 minutami"},
		{"cs", 5 * day, "před 5 dny"},
		{"cs", 5 * year, "před 5 lety"},
		{"en", 0, "just now"},
		{"en", time.Minute, "1 minute ago"},
		{"en", 2 * time.Minute, "2 minutes ago"},
		{"en", time.Hour, "1 hour ago"},
		{"en", 3 * time.Hour, "3 hours ago"},
		{"en", day, "1 day ago"},
		{"en", 2 * day, "2 days ago"},
		{"en", week, "1 week ago"},
		{"en", 3 * week, "3 weeks ago"},
		{"en", month, "1 month ago"},
		{"en", 11 * month, "11 months ago"},
		{"en", year, "1 year ago"},
		{"en", 2 * year, "2 years ago"},
		{"zh", 3 * time.Hour, "3 小时前"},
	} {
		// Half a minute past the mark, so the time the test takes cannot
		// carry a count over a boundary.
		if got := h.TimeAgoLang(c.lang, time.Now().Add(-c.d-30*time.Second)); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.lang, c.d, got, c.want)
		}
	}
}
