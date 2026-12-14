package resource

import (
	"html"
	"regexp"
	"strings"
	"testing"

	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/services/api"
	sv "github.com/webtor-io/web-ui/services/common"
)

// clipPage is a link's page: a clip with desc, or a direct link (kind
// "direct") with none.
func clipPage(kind, name, desc string) *GetData {
	gd := intentPage("", false)
	gd.Args.ID, gd.Resource.ID, gd.Resource.MagnetURI = linkPageID, linkPageID, ""
	gd.Resource.Name, gd.Resource.Size = name, 12582912
	gd.Resource.Link = &api.ResourceLink{Kind: kind, Host: "video.example.org", Desc: desc}
	return gd
}

var descPara = regexp.MustCompile(`(?s)<p data-plot-clamp class="([^"]*)">(.*?)</p>`)

func ogDescription(t *testing.T, og string) string {
	t.Helper()
	m := regexp.MustCompile(`<meta property="og:description" content="([^"]*)">`).FindAllStringSubmatch(og, -1)
	if len(m) != 1 {
		t.Fatalf("%d og:description, want 1:\n%s", len(m), og)
	}
	return html.UnescapeString(m[0][1])
}

// A clip's header says its post's description under the source row, as the
// plot is said: its own lines, clamped by resource/get.js. The share card
// says it too. A direct link has no description and no paragraph.
func TestClipHeaderDesc(t *testing.T) {
	tpl := resourceTemplates(t)
	tr := intentFuncs(t)["t"].(func(string, string) string)
	gd := clipPage(api.LinkKindClip, "A post.mp4", "line one\nline two")
	main := execute(t, tpl, "main", pageContext("en", gd))
	m := descPara.FindAllStringSubmatch(main, -1)
	if len(m) != 1 {
		t.Fatalf("%d description paragraphs, want 1", len(m))
	}
	if !strings.Contains(m[0][1], "whitespace-pre-line") {
		t.Errorf("paragraph class %q: want whitespace-pre-line", m[0][1])
	}
	if m[0][2] != "line one\nline two" {
		t.Errorf("paragraph %q, want the description as it is", m[0][2])
	}
	if src := strings.Index(main, `title="source: video.example.org"`); src < 0 || src > strings.Index(main, "data-plot-clamp") {
		t.Error("the description is not under the source row")
	}
	if got := ogDescription(t, execute(t, tpl, "og", pageContext("en", gd))); got != "line one\nline two" {
		t.Errorf("og:description %q, want the description", got)
	}

	direct := clipPage("direct", "b.mp4", "")
	if strings.Contains(execute(t, tpl, "main", pageContext("en", direct)), "data-plot-clamp") {
		t.Error("a direct link's header has a description paragraph")
	}
	if got := ogDescription(t, execute(t, tpl, "og", pageContext("en", direct))); got != tr("en", "resource.ogShareTagline") {
		t.Errorf("a direct link's og:description %q, want the tagline", got)
	}
}

// The description is the post author's text: it is printed as text, never as
// markup, and an address in it stays words, not a link.
func TestClipHeaderDescEscaped(t *testing.T) {
	tpl := resourceTemplates(t)
	gd := clipPage(api.LinkKindClip, "A post.mp4", "<script>x</script> https://example.org/a more")
	for name, out := range map[string]string{
		"header": execute(t, tpl, "main", pageContext("en", gd)),
		"og":     execute(t, tpl, "og", pageContext("en", gd)),
	} {
		if !strings.Contains(out, "&lt;script&gt;x&lt;/script&gt; https://example.org/a more") {
			t.Errorf("%s: the description is not escaped text", name)
		}
		if strings.Contains(out, "<script>x") || strings.Contains(out, `href="https://example.org/a"`) {
			t.Errorf("%s: the description became markup", name)
		}
	}
}

// A clip's name is its post's title with the file's extension: the header
// says the title. A torrent's or a direct link's name is what it is, dots
// and all.
func TestClipHeaderNameWithoutExt(t *testing.T) {
	tpl := resourceTemplates(t)
	h1 := regexp.MustCompile(`<h1 [^>]*title="([^"]*)">([^<]*)</h1>`)
	cases := []struct {
		name string
		gd   *GetData
		want string
	}{
		{"clip", clipPage(api.LinkKindClip, "A post.mp4", ""), "A post"},
		{"direct link", clipPage("direct", "b.mp4", ""), "b.mp4"},
		{"torrent", func() *GetData { gd := intentPage("", false); gd.Resource.Name = "Sintel.2010"; return gd }(), "Sintel.2010"},
	}
	for _, tc := range cases {
		main := execute(t, tpl, "main", pageContext("en", tc.gd))
		m := h1.FindStringSubmatch(main)
		if m == nil || m[1] != tc.want || m[2] != tc.want {
			t.Errorf("%s: heading %q, want %q", tc.name, m, tc.want)
		}
		if !strings.Contains(main, `alt="`+tc.want+`"`) {
			t.Errorf("%s: the poster's alt is not %q", tc.name, tc.want)
		}
		og := execute(t, tpl, "og", pageContext("en", tc.gd))
		if !strings.Contains(og, `<meta property="og:title" content="`+tc.want+` | Webtor.io">`) {
			t.Errorf("%s: og:title is not %q", tc.name, tc.want)
		}
	}
}

// A clip's <title> is its post's title too: the file is the clip, so no path
// and no extension. The file picked is said only where there is a choice of
// file (more than one): a resource of one file -- a direct link, a
// single-file torrent, a torrent of one file in a folder (rest-api's
// MultiFile is true for it) -- is its name alone; its one path repeated the
// name ("/a.mp4 | a.mp4", 2026-12-11 audit).
func TestClipTitleWithoutExt(t *testing.T) {
	tpl := resourceTemplates(t)
	withItem := func(gd *GetData) *GetData {
		gd.Item = &ra.ListItem{Name: gd.Resource.Name, PathStr: "/" + gd.Resource.Name, Type: ra.ListTypeFile}
		return gd
	}
	cases := []struct {
		name string
		gd   *GetData
		want string
	}{
		{"clip", withItem(clipPage(api.LinkKindClip, "A post.mp4", "")), "A post"},
		{"clip without item", func() *GetData { gd := clipPage(api.LinkKindClip, "A post.mp4", ""); gd.Item = nil; return gd }(), "A post"},
		{"direct link", withItem(clipPage("direct", "b.mp4", "")), "b.mp4"},
		{"single-file torrent", intentPage("", false), "Sintel"},
		{"multi-file torrent", intentPage("", true), "/Sintel/Sintel.mp4 | Sintel"},
		{"multi-file torrent, no file picked", func() *GetData { gd := intentPage("", true); gd.Item = nil; return gd }(), "Sintel"},
		{"one file in a folder", func() *GetData {
			gd := intentPage("", true)
			gd.Resource.FilesCount, gd.List.Items, gd.List.Count = 1, gd.List.Items[:1], 1
			gd.Item = &gd.List.Items[0]
			return gd
		}(), "Sintel"},
	}
	for _, tc := range cases {
		if got := strings.TrimSpace(execute(t, tpl, "title", pageContext("en", tc.gd))); got != tc.want {
			t.Errorf("%s: title %q, want %q", tc.name, got, tc.want)
		}
	}
}

// A post's description as it comes: runs of spaces (a no-break one among
// them showed as a double space on the page, audit m8, 2026-12-11), blank
// lines, and the post's own short link at the end -- said as text (no links
// are made), a dead line. Said with each run of spaces one space, no blank
// lines and no trailing short links; the share card the same. An address
// inside the text stays, and so does one the author ended with: a word or a
// longer path after the host is not a short link (cutting every trailing
// address left "Read more at" with nothing after it, review 2026-12-13).
func TestClipHeaderDescTidy(t *testing.T) {
	tpl := resourceTemplates(t)
	for _, tc := range []struct{ desc, want string }{
		{"  First line.  Second\u00a0 part \n\n\n\tline two,\r\n see https://example.org/a here https://s.example/AbC1x9Zq \n", "First line. Second part\nline two,\nsee https://example.org/a here"},
		{"one line\nhttps://s.example/AbC1\n https://s.example/x2yz  ", "one line"},
		{" https://s.example/AbC1 ", ""},
		{"Read more at https://example.org/article", "Read more at https://example.org/article"},
		{"Full video: https://example.org/v/AbC1x9Zq", "Full video: https://example.org/v/AbC1x9Zq"},
		{"The archive: https://example.org/2024", "The archive: https://example.org/2024"},
		{"Asked: https://example.org/AbC1x9Zq?x=1", "Asked: https://example.org/AbC1x9Zq?x=1"},
	} {
		gd := clipPage(api.LinkKindClip, "A post.mp4", tc.desc)
		main := execute(t, tpl, "main", pageContext("en", gd))
		m := descPara.FindAllStringSubmatch(main, -1)
		if tc.want == "" {
			if len(m) != 0 {
				t.Errorf("%q: a paragraph with nothing to say: %q", tc.desc, m)
			}
			continue
		}
		if len(m) != 1 || html.UnescapeString(m[0][2]) != tc.want {
			t.Errorf("%q: paragraph %q, want %q", tc.desc, m, tc.want)
		}
		if got := ogDescription(t, execute(t, tpl, "og", pageContext("en", gd))); got != tc.want {
			t.Errorf("%q: og:description %q, want %q", tc.desc, got, tc.want)
		}
	}
}

// A clip's file is the clip: its row in the file card says the page's title
// -- not the name the platform made of the post's caption, cut mid-word with
// an ellipsis glued to the extension ("A caption cut mid-wo….mp4", audit m8) -- and a
// demo item's title where the values give one, as the h1. Any other file
// says its own name.
func TestClipFileRowSaysTheTitle(t *testing.T) {
	tpl := resourceTemplates(t)
	h2 := regexp.MustCompile(`<h2 [^>]*title="([^"]*)">([^<]*)</h2>`)
	withItem := func(gd *GetData, name string) *GetData {
		gd.Item = &ra.ListItem{ID: "item", Name: name, PathStr: "/" + name, Type: ra.ListTypeFile, MediaFormat: ra.Video}
		return gd
	}
	demo := withItem(clipPage(api.LinkKindClip, "A post.mp4", ""), "A post cut mid-wo\u2026.mp4")
	demo.Demo = &sv.DemoExample{Kind: "post", ID: linkPageID, Title: "The demo's title"}
	torrent := intentPage("", false)
	for _, tc := range []struct {
		name string
		gd   *GetData
		want string
	}{
		{"clip", withItem(clipPage(api.LinkKindClip, "A post.mp4", ""), "A post cut mid-wo\u2026.mp4"), "A post"},
		{"demo clip", demo, "The demo's title"},
		{"direct link", withItem(clipPage("direct", "b.mp4", ""), "b.mp4"), "b.mp4"},
		{"torrent", torrent, torrent.Item.Name},
	} {
		m := h2.FindStringSubmatch(execute(t, tpl, "file", pageContext("en", tc.gd)))
		if m == nil || html.UnescapeString(m[1]) != tc.want || html.UnescapeString(m[2]) != tc.want {
			t.Errorf("%s: file row %q, want %q", tc.name, m, tc.want)
		}
	}
}
