package legal

import (
	"bytes"
	"html/template"
	"regexp"
	"strings"
	"testing"
)

// ownContent is §12.6 as the owner worded it (2026-12-09): the clause the
// footer of every platform page links to (#own-content).
const ownContent = `<span class="font-semibold">12.6. A tool for your own content.</span> Links to social media posts let you watch and download content you posted yourself, or content whose rights holder has allowed you to. Use them only for such content. Webtor does not check this for you. Content added in breach of this rule is removed under §4, and repeated breaches may lead to account termination under §7.`

// TestTermsSayTheLinksAreForOwnContent: with links on, the terms carry §12.6
// word for word, under its anchor, after 12.4 and after 12.5 where links are
// saved to Vault (linkVaultEnabled, url-import Э3), and §4 and §7 are the
// sections it names: removal and termination. With links off there is no §12
// and no 12.6.
func TestTermsSayTheLinksAreForOwnContent(t *testing.T) {
	renderWith := func(links, vault bool) string {
		t.Helper()
		tpl := template.Must(template.New("").Funcs(template.FuncMap{
			"linksEnabled":     func() bool { return links },
			"linkVaultEnabled": func() bool { return vault },
		}).ParseFiles("../../templates/views/legal/tos.html"))
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "main", nil); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	render := func(links bool) string { t.Helper(); return renderWith(links, false) }
	if v := renderWith(true, true); !(strings.Index(v, "12.4. ") < strings.Index(v, "12.5. ") && strings.Index(v, "12.5. ") < strings.Index(v, "12.6. ")) {
		t.Errorf("links saved to Vault: 12.4, 12.5, 12.6 not in that order")
	}
	if strings.Contains(render(true), "12.5. ") {
		t.Error("12.5 without links saved to Vault")
	}
	on := render(true)
	clause := regexp.MustCompile(`<p id="own-content"[^>]*>(.*?)</p>`).FindAllStringSubmatch(on, -1)
	if len(clause) != 1 {
		t.Fatalf("links on: %d paragraphs with id=own-content, want 1", len(clause))
	}
	if clause[0][1] != ownContent {
		t.Errorf("links on: §12.6 reads\n%s\nwant\n%s", clause[0][1], ownContent)
	}
	if i, j := strings.Index(on, "12.4. "), strings.Index(on, "12.6. "); i < 0 || j < i {
		t.Errorf("links on: 12.6 at %d, not after 12.4 (at %d)", j, i)
	}
	for _, h := range []string{">4. Content Moderation &amp; Enforcement</h2>", ">7. Termination</h2>"} {
		if !strings.Contains(on, h) {
			t.Errorf("§12.6 names a section the terms do not have: no %q", h)
		}
	}
	off := render(false)
	for _, s := range []string{"own-content", "12.6.", "12. Links to Media"} {
		if strings.Contains(off, s) {
			t.Errorf("links off: %q in the terms", s)
		}
	}
}
