package web

import (
	"fmt"
	"html/template"
	"time"
)

// LocalTimeHTML renders a moment as a <time> tag that lib/localDate.js
// rewrites into the viewer's time zone and language:
//
//	<time datetime="2027-01-12T00:00:00Z" data-localize-date="date" class="whitespace-nowrap">2027-01-12</time>
//
// withTime: data-localize-date="datetime", text "2027-01-12 00:00 UTC".
// Without JS the text stays this ISO form in UTC.
func LocalTimeHTML(t time.Time, withTime bool) template.HTML {
	t = t.UTC()
	kind, text := "date", t.Format("2006-01-02")
	if withTime {
		kind, text = "datetime", t.Format("2006-01-02 15:04 UTC")
	}
	return template.HTML(fmt.Sprintf(`<time datetime="%s" data-localize-date="%s" class="whitespace-nowrap">%s</time>`,
		t.Format(time.RFC3339), kind, text))
}
