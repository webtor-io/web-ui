package offer

import "testing"

func TestDisplayTierName(t *testing.T) {
	for in, want := range map[string]string{"silver": "Silver", "gold": "Gold", "": ""} {
		if got := DisplayTierName(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestPassTerm(t *testing.T) {
	for _, c := range []struct {
		days int
		unit string
		n    int
	}{{7, "weeks", 1}, {14, "weeks", 2}, {28, "weeks", 4}, {10, "days", 10}, {1, "days", 1}, {0, "days", 0}} {
		if unit, n := PassTerm(c.days); unit != c.unit || n != c.n {
			t.Errorf("%d: %s/%d, want %s/%d", c.days, unit, n, c.unit, c.n)
		}
	}
}
