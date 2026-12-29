package template

import (
	"bytes"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"
)

var tplCalled = regexp.MustCompile(`template "(\w[^"]*)"`)

// The layout hands the tracker the bucket as a number and the arm as a string:
// a quoted bucket would be dropped by sessionData, and bucket 0 is a bucket.
func TestLayoutHandsTheBucketToTheTracker(t *testing.T) {
	f := "../../templates/layouts/main.html"
	tpl, err := template.New("main.html").Funcs(stubFuncs(t, template.FuncMap{}, f)).ParseFiles(f)
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range tplCalled.FindAllStringSubmatch(string(src), -1) {
		if tpl.Lookup(m[1]) == nil {
			template.Must(tpl.New(m[1]).Parse(""))
		}
	}
	render := func(bucket int, arm string) string {
		var buf bytes.Buffer
		ctx := map[string]any{"NxBucket": bucket, "Arm": arm, "SessionID": "sid", "CSRF": "x", "Lang": "en"}
		if err := tpl.ExecuteTemplate(&buf, "main.html", ctx); err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(buf.String()), " ")
	}
	out := render(0, "control")
	for _, w := range []string{`window._nxBucket = 0 ;`, `window._nxArm = "control";`} {
		if !strings.Contains(out, w) {
			t.Errorf("missing %q in:\n%s", w, out)
		}
	}
	if out := render(-1, "treatment"); !strings.Contains(out, `window._nxBucket = -1 ;`) {
		t.Errorf("bucket -1 not rendered as a number:\n%s", out)
	}
}
