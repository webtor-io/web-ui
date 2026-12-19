package web

import (
	"testing"
	"time"
)

func TestLocalTimeHTML(t *testing.T) {
	midnight := time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name     string
		t        time.Time
		withTime bool
		want     string
	}{
		{"date", midnight, false,
			`<time datetime="2027-01-12T00:00:00Z" data-localize-date="date" class="whitespace-nowrap">2027-01-12</time>`},
		{"date and time", midnight, true,
			`<time datetime="2027-01-12T00:00:00Z" data-localize-date="datetime" class="whitespace-nowrap">2027-01-12 00:00 UTC</time>`},
		{"converted to UTC", time.Date(2027, 1, 12, 3, 0, 0, 0, time.FixedZone("MSK", 3*3600)), false,
			`<time datetime="2027-01-12T00:00:00Z" data-localize-date="date" class="whitespace-nowrap">2027-01-12</time>`},
	} {
		if got := string(LocalTimeHTML(c.t, c.withTime)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
