package template

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"
)

func renderLegal(t *testing.T, file string, links bool) string {
	t.Helper()
	return renderLegalWith(t, file, links, false)
}

func renderLegalWith(t *testing.T, file string, links, linkVault bool) string {
	t.Helper()
	tpl, err := template.New(file).
		Funcs(template.FuncMap{
			"aiProvider":       func() string { return "" },
			"aiEnabled":        func() bool { return false },
			"linksEnabled":     func() bool { return links },
			"linkVaultEnabled": func() bool { return linkVault },
			"domain":           func() string { return "https://example.org" },
			"guestLibraryOn":   func() bool { return false },
		}).
		ParseFiles("../../templates/views/legal/" + file)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", nil); err != nil {
		t.Fatal(err)
	}
	return whitespace.ReplaceAllString(buf.String(), " ")
}

func TestTermsSayLinks(t *testing.T) {
	const head = "12. Links to Media"
	phrases := []string{
		head,
		"two small fragments of the file",
		"for at most a day",
		"links must not carry access keys or signatures, and those we recognise are refused",
		"Links matching the blocklist are refused when added",
		"A resource opened from a link is shared the same way",
		"or link and cascading removal",
		"The same file at other addresses of the same site is blocked too",
	}
	on, off := renderLegal(t, "tos.html", true), renderLegal(t, "tos.html", false)
	for _, p := range phrases {
		if !strings.Contains(on, p) {
			t.Errorf("links on: terms lack %q", p)
		}
		if strings.Contains(off, p) {
			t.Errorf("links off: terms have %q", p)
		}
	}
	for _, out := range []string{on, off} {
		if !strings.Contains(out, "(except your own uploads, see §11.2)") {
			t.Error("terms lack the uploads exception")
		}
	}
	// The parts of the plan that belong to later stages stay out of §12.
	sec := on[strings.Index(on, head):]
	for _, banned := range []string{"Vault", "post of a supported service", "parts"} {
		if strings.Contains(sec, banned) {
			t.Errorf("§12 mentions %q", banned)
		}
	}
}

// A link saved to Vault (url-import Э3): 12.5 says the copy is kept while
// pledges support it and goes on a valid notice -- only where links and their
// copies are on.
func TestTermsSayLinkCopy(t *testing.T) {
	const p = "12.5. Vault copy."
	out := renderLegalWith(t, "tos.html", true, true)
	if !strings.Contains(out, p) || !strings.Contains(out, "keeps a copy of the file while pledges support it") || !strings.Contains(out, "The copy is removed after a valid notice under §4.") {
		t.Error("links and copies on: terms lack 12.5")
	}
	for _, c := range [][2]bool{{true, false}, {false, true}} {
		if strings.Contains(renderLegalWith(t, "tos.html", c[0], c[1]), p) {
			t.Errorf("links %v, copies %v: terms have 12.5", c[0], c[1])
		}
	}
}

func TestPrivacySaysSharedRecord(t *testing.T) {
	const phrase = "kept as a shared resource record that is not linked to your account"
	if out := renderLegal(t, "privacy.html", true); !strings.Contains(out, phrase) {
		t.Errorf("links on: privacy lacks %q", phrase)
	}
	if out := renderLegal(t, "privacy.html", false); strings.Contains(out, phrase) {
		t.Errorf("links off: privacy has %q", phrase)
	}
}

// Adding a link to a post (url-import E4): what our servers read, said
// without naming any service, only where links are on.
func TestPrivacySaysClips(t *testing.T) {
	const phrase = "a public post of a video service we support"
	on, off := renderLegal(t, "privacy.html", true), renderLegal(t, "privacy.html", false)
	if !strings.Contains(on, phrase) || !strings.Contains(on, "the service sees our servers, not you") {
		t.Errorf("links on: privacy lacks what adding a post reads")
	}
	if strings.Contains(off, phrase) {
		t.Errorf("links off: privacy has %q", phrase)
	}
}

// A clip's picture (design/2026-12-07-clip-poster.md): the owner's sentence
// as approved, only where links are on.
func TestPrivacySaysClipPicture(t *testing.T) {
	const phrase = "keep its title and description in that shared record and its preview picture, which our servers download from the service (your browser does not); a post without one gets a frame taken from the video once, when it is added. The title, description and picture are shown on the page of that link."
	on, off := renderLegal(t, "privacy.html", true), renderLegal(t, "privacy.html", false)
	if !strings.Contains(on, phrase) {
		t.Errorf("links on: privacy lacks %q", phrase)
	}
	if strings.Contains(off, "a post without one gets a frame") {
		t.Error("links off: privacy speaks of a post's picture")
	}
	if !strings.Contains(on, "Last updated: December 22, 2026") {
		t.Error("privacy's Last updated is not the release day")
	}
}

func TestLLMsTxtSaysLinks(t *testing.T) {
	b, err := os.ReadFile("../../pub/llms.txt")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, p := range []string{"links to media on other sites", "cached for at most a day", "a linked file saved to Vault is kept while pledges support it", "keeps a torrent or a linked file stored on Webtor"} {
		if !strings.Contains(s, p) {
			t.Errorf("pub/llms.txt lacks %q", p)
		}
	}
	if strings.Contains(s, "nothing is published on Webtor") {
		t.Error("pub/llms.txt still says nothing is published on Webtor")
	}
}

func TestDMCAIdentifiesBySource(t *testing.T) {
	const phrase = "by the address of its source"
	if out := renderLegal(t, "dmca.html", true); !strings.Contains(out, phrase) {
		t.Errorf("links on: DMCA page lacks %q", phrase)
	}
	if out := renderLegal(t, "dmca.html", false); strings.Contains(out, phrase) {
		t.Errorf("links off: DMCA page has %q", phrase)
	}
}

// Collections (design library-collections-2026-12-12 §5.7): what is kept and
// that the export has them. Collections need nothing but the database, so
// the text is not gated.
func TestPrivacySaysCollections(t *testing.T) {
	for _, links := range []bool{true, false} {
		out := renderLegal(t, "privacy.html", links)
		for _, p := range []string{
			"and the collections you sort it into, with the names you give them",
			"profile, library and your collections, watch history",
		} {
			if !strings.Contains(out, p) {
				t.Errorf("links %v: privacy lacks %q", links, p)
			}
		}
	}
}
