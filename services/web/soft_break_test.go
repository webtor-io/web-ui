package web

import "testing"

// A name is user data: escaped first, then the <wbr>s go in, and only
// after dots and underscores.
func TestSoftBreak(t *testing.T) {
	for in, want := range map[string]string{
		"Show.S01_E02-GROUP": "Show.<wbr>S01_<wbr>E02-GROUP",
		`<b x="1">a.b</b>`:   `&lt;b x=&#34;1&#34;&gt;a.<wbr>b&lt;/b&gt;`,
		"plain name":         "plain name",
	} {
		if got := string((&Helper{}).SoftBreak(in)); got != want {
			t.Errorf("SoftBreak(%q) = %q, want %q", in, got, want)
		}
	}
}
