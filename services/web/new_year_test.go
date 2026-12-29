package web

import (
	"testing"
	"time"
)

func TestIsNewYear(t *testing.T) {
	msk := time.FixedZone("MSK", 3*60*60)
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{time.Date(2026, 12, 17, 23, 59, 59, 0, time.UTC), false},
		{time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC), true},
		{time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), true},
		{time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{time.Date(2027, 1, 14, 23, 59, 59, 0, time.UTC), true},
		{time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC), false},
		// The server's zone does not move the edges.
		{time.Date(2026, 12, 18, 2, 0, 0, 0, msk), false},
		{time.Date(2027, 1, 15, 2, 0, 0, 0, msk), true},
		// Same days of other months, and the next winter.
		{time.Date(2027, 11, 20, 12, 0, 0, 0, time.UTC), false},
		{time.Date(2027, 2, 10, 12, 0, 0, 0, time.UTC), false},
		{time.Date(2027, 12, 25, 12, 0, 0, 0, time.UTC), true},
	} {
		if got := isNewYear(tc.at); got != tc.want {
			t.Errorf("isNewYear(%s) = %v, want %v", tc.at.Format(time.RFC3339), got, tc.want)
		}
	}
}
