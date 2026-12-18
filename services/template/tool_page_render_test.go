package template

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"

	hc "github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/platforms"
)

func renderHeading(t *testing.T, tpl *template.Template, tool *hc.Tool) string {
	t.Helper()
	ctx := map[string]interface{}{"Lang": "en"}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "tool_heading", map[string]interface{}{"Ctx": ctx, "Data": tool}); err != nil {
		t.Fatalf("render /%s: %v", tool.Url, err)
	}
	return strings.TrimSpace(whitespace.ReplaceAllString(buf.String(), " "))
}

var h1Re = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)

// TestGuideHeadingIsTheQuestion: on a guide the H1 is the question in the
// Title and the Benefit is the line under it. Google shows the H1 in place of
// our <title> on these pages, and a Benefit-only H1 put a fragment ("Without
// Installing a Torrent Client") in the result with the question dropped.
func TestGuideHeadingIsTheQuestion(t *testing.T) {
	tpl := aboutTemplates(t)
	guides := 0
	for i := range hc.Tools {
		tool := &hc.Tools[i]
		if !tool.Guide {
			continue
		}
		guides++
		t.Run(tool.Url, func(t *testing.T) {
			out := renderHeading(t, tpl, tool)
			h1s := h1Re.FindAllStringSubmatch(out, -1)
			if len(h1s) != 1 {
				t.Fatalf("%d <h1> rendered, want exactly one: %s", len(h1s), out)
			}
			if !strings.Contains(h1s[0][1], tool.Title) {
				t.Errorf("the H1 does not carry the question (%s): %s", tool.Title, h1s[0][1])
			}
			if strings.Contains(h1s[0][1], tool.Benefit) {
				t.Errorf("the H1 still carries the benefit (%s): %s", tool.Benefit, h1s[0][1])
			}
			rest := out[strings.Index(out, "</h1>"):]
			if !regexp.MustCompile(`<p[^>]*>` + regexp.QuoteMeta(tool.Benefit) + `</p>`).MatchString(rest) {
				t.Errorf("the benefit is not the line under the H1: %s", out)
			}
		})
	}
	// Without a guide in the list the checks above pass by running nothing.
	if guides == 0 {
		t.Fatal("no tool is marked Guide — the test ran against nothing")
	}
}

// TestToolHeadingIsUnchangedOutsideGuides pins every other tool page to the
// hero H1 it had before guides got their own: the Benefit, byte for byte the
// markup templates/views/index.html used to inline.
func TestToolHeadingIsUnchangedOutsideGuides(t *testing.T) {
	tpl := aboutTemplates(t)
	others := 0
	for i := range hc.Tools {
		tool := &hc.Tools[i]
		if tool.Guide {
			continue
		}
		others++
		t.Run(tool.Url, func(t *testing.T) {
			want := fmt.Sprintf(`<h1 class="hero-title relative z-10 text-[clamp(2.4rem,5vw,3.8rem)] font-extrabold tracking-tighter leading-[1.1] max-w-[780px] mb-5 text-balance"> <span class="gradient-text">%s</span> </h1>`, tool.Benefit)
			if got := renderHeading(t, tpl, tool); got != want {
				t.Errorf("heading changed:\n got %s\nwant %s", got, want)
			}
		})
	}
	if others == 0 {
		t.Fatal("every tool is a guide — the test ran against nothing")
	}
}

// aboutPageTemplates adds templates/partials/about.html — the whole tool/home
// page body with its shared FAQ — to the about partials, with stubs for the
// funcs it calls. Every stub stands for a func the template manager
// registers (web.Helper, i18n.Helper, recommendations.Helper).
func aboutPageTemplates(t *testing.T) *template.Template {
	t.Helper()
	return parseAboutTemplates(t, aboutPageFuncs(),
		"../../templates/partials/about.html",
		"../../templates/partials/about/*.html")
}

// aboutPageFuncs are aboutFuncs plus the stubs about.html itself calls.
// faqSchema echoes its pairs as an HTML comment so a rendered FAQ section
// shows which questions went into the JSON-LD, in order; like the real one
// it skips an empty pair.
func aboutPageFuncs() template.FuncMap {
	funcs := aboutFuncs()
	funcs["kebabToSnake"] = func(s string) string { return strings.ReplaceAll(s, "-", "_") }
	funcs["faqSchema"] = func(lang string, more [][2]string, pairs ...string) template.HTML {
		var kept []string
		for _, p := range pairs {
			if p != "" {
				kept = append(kept, p)
			}
		}
		for _, p := range more {
			kept = append(kept, p[0]+"|"+p[1])
		}
		return template.HTML("<!--faq: " + strings.Join(kept, " ") + "-->")
	}
	// web.Helper.ToolFaq: nil-safe Tool.FaqPairs.
	funcs["toolFaq"] = func(tool *hc.Tool) [][2]string {
		if tool == nil {
			return nil
		}
		return tool.FaqPairs()
	}
	funcs["aiEnabled"] = func() bool { return true }
	funcs["aiFreeQuota"] = func() int { return 0 }
	funcs["aiPaidQuota"] = func() int { return 0 }
	// recommendations.Helper.AiProvider: production's provider.
	funcs["aiProvider"] = func() string { return "openai" }
	funcs["blogLang"] = func(lang string) string { return lang }
	funcs["tools"] = func() []hc.Tool { return hc.Tools }
	// web.Helper.RelatedTools.
	funcs["relatedTools"] = func(tool *hc.Tool) []hc.Tool { return hc.Related(tool) }
	funcs["apiDocsURL"] = func() string { return "" }
	// web.Helper.HasAuth; a context without a user is a guest's here.
	funcs["hasAuth"] = func(u *auth.User) bool { return u != nil && u.HasAuth() }
	// web.Helper.DemoHash, DemoFile: no DEMO_MAGNET, no DEMO_FILE.
	funcs["demoHash"] = func() string { return "" }
	funcs["demoFile"] = func() string { return "" }
	return funcs
}

// The webtor-cli card plays DEMO_MAGNET's torrent and says it launched
// DEMO_FILE; without them it shows the command with a placeholder and no
// "launched" line, and never another torrent's hash.
func TestAboutCLIFollowsDemoValues(t *testing.T) {
	const hash = "13579bdf02468ace13579bdf02468ace13579bdf"
	for _, tc := range []struct {
		name, hash, file string
		echo, launched   string
	}{
		{"no demo", "", "/Sample/sample.mp4", `echo "magnet:?xt=urn:btih:…" | webtor play`, ""},
		{"demo, no file", hash, "", `echo "magnet:?xt=urn:btih:` + hash + `" | webtor play`, ""},
		{"demo and file", hash, "/Sample/sample.mp4", `echo "magnet:?xt=urn:btih:` + hash + `" | webtor play`, "launched vlc: Sample/sample.mp4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			funcs := aboutPageFuncs()
			funcs["demoHash"] = func() string { return tc.hash }
			funcs["demoFile"] = func() string { return tc.file }
			tpl := parseAboutTemplates(t, funcs, "../../templates/partials/about.html", "../../templates/partials/about/*.html")
			var buf bytes.Buffer
			ctx := map[string]interface{}{"Lang": "en", "Data": map[string]interface{}{"Tool": (*hc.Tool)(nil), "Instruction": ""}}
			if err := tpl.ExecuteTemplate(&buf, "about", ctx); err != nil {
				t.Fatal(err)
			}
			out := buf.String()
			for _, want := range []string{"brew install webtor-io/tap/webtor", tc.echo} {
				if !strings.Contains(out, want) {
					t.Errorf("no %q", want)
				}
			}
			if n := strings.Count(out, "btih:"); n != 1 {
				t.Errorf("%d magnets, want the one command", n)
			}
			if got := strings.Contains(out, "launched vlc"); got != (tc.launched != "") || (got && !strings.Contains(out, tc.launched)) {
				t.Errorf("launched line rendered %v, want %q", got, tc.launched)
			}
		})
	}
}

var faqSectionRe = regexp.MustCompile(`(?s)<section id="faq".*?</section>`)
var siteHrefRe = regexp.MustCompile(`href="/([a-z0-9-]+)"`)

// faqLinks renders the page body for tool (nil = the home page) and returns
// the site links inside its FAQ section, in order.
func faqLinks(t *testing.T, tpl *template.Template, tool *hc.Tool) []string {
	t.Helper()
	instruction := ""
	if tool != nil {
		instruction = tool.Url
	}
	ctx := map[string]interface{}{
		"Lang": "en",
		"Data": map[string]interface{}{"Tool": tool, "Instruction": instruction},
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "about", ctx); err != nil {
		t.Fatalf("render about: %v", err)
	}
	faq := faqSectionRe.FindString(buf.String())
	if faq == "" {
		t.Fatal("no FAQ section rendered")
	}
	var out []string
	for _, m := range siteHrefRe.FindAllStringSubmatch(faq, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestFAQDoesNotLinkAGuideToItself: the FAQ is shared by the home page and all
// tool pages, and its answers point at the guides. On a guide, the link to
// that guide is a link to the page the reader is on — it is dropped there and
// only there.
func TestFAQDoesNotLinkAGuideToItself(t *testing.T) {
	tpl := aboutPageTemplates(t)
	home := faqLinks(t, tpl, nil)

	// The home page links every guide; otherwise a guide's own page would
	// pass below without the FAQ ever having linked it.
	for _, tool := range hc.Tools {
		if tool.Guide && !contains(home, tool.Url) {
			t.Fatalf("the home FAQ does not link /%s (links: %v) — the self-link check would be vacuous for it", tool.Url, home)
		}
	}

	for name, tool := range faqPages() {
		if tool == nil {
			continue
		}
		t.Run(name, func(t *testing.T) {
			want := home
			if tool.Guide {
				want = without(home, tool.Url)
			}
			got := faqLinks(t, tpl, tool)
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("FAQ links = %v, want %v", got, want)
			}
		})
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func without(list []string, s string) []string {
	var out []string
	for _, v := range list {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

// TestFreeCapLineFollowsTheCatalog: the comparison on /watch-torrents-ios
// states the free plan's speed cap with the catalog's number, and only when
// there is a cap to state and a plan that lifts it. A deployment without the
// storefront catalog renders no such line rather than a number or a plan it
// does not have.
func TestFreeCapLineFollowsTheCatalog(t *testing.T) {
	var ios *hc.Tool
	for i := range hc.Tools {
		if hc.Tools[i].Url == "watch-torrents-ios" {
			ios = &hc.Tools[i]
		}
	}
	if ios == nil {
		t.Fatal("/watch-torrents-ios is not in the tool list")
	}
	const key = "tool.watchTorrentsIos.about.utorrent.cap"
	for _, tc := range []struct {
		name  string
		plans bool
		rate  int
		want  bool
	}{
		{"production catalog", true, 5, true},
		{"no catalog", false, 0, false},
		{"plans, but the free tier is uncapped", true, 0, false},
		{"a capped free tier, but nothing to buy", false, 5, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			funcs := aboutFuncs()
			funcs["hasPlans"] = func() bool { return tc.plans }
			funcs["freeRateMbps"] = func() int { return tc.rate }
			// Echo the params too, so the number is seen to come through.
			funcs["tp"] = func(lang, key string, args ...interface{}) string { return fmt.Sprint(key, args) }
			out := renderAbout(t, parseAboutTemplates(t, funcs, "../../templates/partials/about/*.html"), *ios)
			if got := strings.Contains(out, key); got != tc.want {
				t.Fatalf("cap line rendered = %v, want %v", got, tc.want)
			}
			if tc.want && !strings.Contains(out, key+"[Rate 5]") {
				t.Errorf("the cap line does not quote the catalog's rate: %s", out)
			}
		})
	}
}

// The SDK card advertises embedding, so it shows only where the instance
// serves embeds; without it the API card spans the row it leaves.
func TestAboutSDKCardFollowsEmbed(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		funcs := aboutPageFuncs()
		funcs["apiDocsURL"] = func() string { return "/api/v1/docs/index.html" }
		funcs["embedEnabled"] = func() bool { return enabled }
		tpl := parseAboutTemplates(t, funcs,
			"../../templates/partials/about.html",
			"../../templates/partials/about/*.html")
		var buf bytes.Buffer
		// A typed nil, as handlers/index passes it: Data.Tool is a *common.Tool.
		ctx := map[string]interface{}{"Lang": "en", "Data": map[string]interface{}{"Tool": (*hc.Tool)(nil), "Instruction": ""}}
		if err := tpl.ExecuteTemplate(&buf, "about", ctx); err != nil {
			t.Fatal(err)
		}
		out := buf.String()
		if got := strings.Contains(out, `data-umami-event="home-embed-sdk"`); got != enabled {
			t.Errorf("embedEnabled=%v: SDK card rendered=%v", enabled, got)
		}
		if got := strings.Contains(out, `class="group card md:col-span-2 `); got == enabled {
			t.Errorf("embedEnabled=%v: API card spans two columns=%v", enabled, got)
		}
	}
}

// TestUploadsPageHasNoTorrentBlocks: the page about uploading one's own files
// (Tool.Uploads) leaves out the shared blocks that speak of torrents -- the
// stats strip ("torrents processed"), the trust strip ("no client", "your IP
// stays out of the swarm"), the torrent toolkit and the shared FAQ with its
// JSON-LD -- and its closing CTA says to sign in and drop files rather than
// "no signup, paste a magnet". It keeps its own sections and the related
// pages. Every other page, the home page among them, keeps all of it.
func TestUploadsPageHasNoTorrentBlocks(t *testing.T) {
	tpl := aboutPageTemplates(t)
	torrentBlocks := []string{"about.stats.torrents", "about.trust.ipPrivate", `id="features"`, `id="faq"`, "<!--faq:", "about.cta.subtitle"}
	pages := map[string]*hc.Tool{"home": nil}
	for i := range hc.Tools {
		pages[hc.Tools[i].Url] = &hc.Tools[i]
	}
	own := 0
	for name, tool := range pages {
		t.Run(name, func(t *testing.T) {
			instruction := ""
			if tool != nil {
				instruction = tool.Url
			}
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, "about", map[string]interface{}{
				"Lang": "en",
				"Data": map[string]interface{}{"Tool": tool, "Instruction": instruction},
			}); err != nil {
				t.Fatalf("render about: %v", err)
			}
			out := buf.String()
			uploads := tool != nil && tool.Uploads
			if uploads {
				own++
			}
			for _, s := range torrentBlocks {
				if got := strings.Contains(out, s); got == uploads {
					t.Errorf("%q rendered: %v, want %v", s, got, !uploads)
				}
			}
			// The CTA: its own line there, the same heading and button everywhere.
			if got := strings.Contains(out, "about.cta.ownFiles"); got != uploads {
				t.Errorf("the own-files CTA line rendered: %v, want %v", got, uploads)
			}
			for _, s := range []string{"about.cta.title", "about.cta.button"} {
				if !strings.Contains(out, s) {
					t.Errorf("no %s", s)
				}
			}
			// Its button scrolls to the drop zone, the others to the top as before.
			if got := strings.Contains(out, "querySelector('.dropzone')"); got != uploads {
				t.Errorf("the CTA scrolls to the drop zone: %v, want %v", got, uploads)
			}
			if tool != nil {
				for _, s := range []string{`id="how"`, `id="related-tools"`} {
					if !strings.Contains(out, s) {
						t.Errorf("no %s", s)
					}
				}
				// The related cards stay, under a heading that does not call
				// them "more torrent tools" there, and with no line under it
				// about a client nobody installs to upload a file.
				for s, want := range map[string]bool{"tool.related.more": uploads, "tool.related.title": !uploads, "tool.related.subtitle": !uploads} {
					if got := strings.Contains(out, s); got != want {
						t.Errorf("%s rendered: %v, want %v", s, got, want)
					}
				}
			}
		})
	}
	if own == 0 {
		t.Fatal("no tool is marked Uploads — the test ran against nothing")
	}
}

// The closing line on the page about one's own files asks a guest to sign in
// and drop files; a signed-in user is only told where to drop them. The other
// pages say the same to both.
func TestOwnFilesCTATellsOnlyAGuestToSignIn(t *testing.T) {
	tpl := aboutPageTemplates(t)
	for _, tc := range []struct {
		page     string
		signedIn bool
		want     string
	}{
		{"private-cloud-media-server", false, "about.cta.ownFiles"},
		{"private-cloud-media-server", true, "about.cta.dropFiles"},
		{"magnet-to-torrent", false, "about.cta.subtitle"},
		{"magnet-to-torrent", true, "about.cta.subtitle"},
	} {
		t.Run(fmt.Sprintf("%s, signed in %v", tc.page, tc.signedIn), func(t *testing.T) {
			tool := hc.ToolByURL(tc.page)
			if tool == nil {
				t.Fatalf("no page %s", tc.page)
			}
			user := &auth.User{}
			if tc.signedIn {
				user.ID = uuid.NewV4()
			}
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, "about", map[string]interface{}{
				"Lang": "en", "User": user,
				"Data": map[string]interface{}{"Tool": tool, "Instruction": tool.Url},
			}); err != nil {
				t.Fatalf("render about: %v", err)
			}
			i := strings.Index(buf.String(), "about.cta.title")
			if i < 0 {
				t.Fatal("no CTA")
			}
			cta := buf.String()[i:]
			for _, k := range []string{"about.cta.ownFiles", "about.cta.dropFiles", "about.cta.subtitle"} {
				if got := strings.Contains(cta, k); got != (k == tc.want) {
					t.Errorf("%s rendered: %v, want %v", k, got, k == tc.want)
				}
			}
		})
	}
}

var relatedSectionRe = regexp.MustCompile(`(?s)<section id="related-tools".*?</section>`)

// TestRelatedCardsFollowTheList: under a platform page the cards are the other
// platform pages the list has now, under a static page the static pages, as
// before. A platform page with no other platform on the list renders no
// "related" section rather than a heading over an empty grid.
func TestRelatedCardsFollowTheList(t *testing.T) {
	saved := slices.Clone(hc.Tools)
	t.Cleanup(func() { hc.Tools = saved })
	on := map[string]bool{"example": true, "other": true}
	hc.AddPlatformPages([]platforms.Site{
		{Name: "example", Label: "Example", Slug: "example-video-downloader"},
		{Name: "other", Label: "Other", Slug: "other-video-downloader"},
	}, func(name string) bool { return on[name] }, func(string, string, map[string]any) error { return nil })
	tpl := aboutPageTemplates(t)
	related := func(page string) (string, bool) {
		tool := hc.ToolByURL(page)
		if tool == nil {
			t.Fatalf("no page %s", page)
		}
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "about", map[string]interface{}{
			"Lang": "en",
			"Data": map[string]interface{}{"Tool": tool, "Instruction": tool.Url},
		}); err != nil {
			t.Fatalf("render about: %v", err)
		}
		s := relatedSectionRe.FindString(buf.String())
		return s, s != ""
	}

	s, ok := related("example-video-downloader")
	if !ok || !strings.Contains(s, `href="/other-video-downloader"`) || strings.Contains(s, `href="/magnet-to-torrent"`) {
		t.Errorf("example, other on: related %q, want the other platform page only", s)
	}
	s, _ = related("magnet-to-torrent")
	if strings.Contains(s, "-video-downloader") || !strings.Contains(s, `href="/torrent-to-magnet"`) {
		t.Errorf("magnet-to-torrent: related %q, want the static pages only", s)
	}
	on["other"] = false
	if s, ok := related("example-video-downloader"); ok {
		t.Errorf("example alone on the list: related section rendered: %q", s)
	}
}

// TestPlatformPageHasNoTorrentBlocks: a page about a platform's public posts
// (Tool.Platform) leaves out what the page about one's own files leaves out --
// the stats and trust strips, the torrent toolkit, the shared FAQ and its
// JSON-LD, the torrent CTA line -- and says, under a neutral heading over the
// other platform pages, to paste a post's link. With no other platform on the
// list it has no related section at all.
func TestPlatformPageHasNoTorrentBlocks(t *testing.T) {
	tool := &hc.Tool{Url: "example-video-downloader", Platform: "example", Title: "tool.exampleVideoDownloader.title",
		Benefit: "tool.exampleVideoDownloader.benefit", Description: "tool.exampleVideoDownloader.description",
		Sections: []hc.AboutSection{{Kind: hc.AboutSteps, Key: "steps", Badge: "howItWorks", Accent: "pink",
			Prefix: "tool.exampleVideoDownloader.about"}}}
	other := hc.Tool{Url: "other-video-downloader", Platform: "other", Title: "tool.otherVideoDownloader.title",
		Benefit: "tool.otherVideoDownloader.benefit", Description: "tool.otherVideoDownloader.description"}
	render := func(related []hc.Tool) string {
		funcs := aboutPageFuncs()
		funcs["relatedTools"] = func(*hc.Tool) []hc.Tool { return related }
		tpl := parseAboutTemplates(t, funcs, "../../templates/partials/about.html", "../../templates/partials/about/*.html")
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "about", map[string]interface{}{
			"Lang": "en",
			"Data": map[string]interface{}{"Tool": tool, "Instruction": tool.Url},
		}); err != nil {
			t.Fatalf("render about: %v", err)
		}
		return buf.String()
	}
	out := render([]hc.Tool{other})
	for _, s := range []string{"about.stats.torrents", "about.trust.ipPrivate", `id="features"`, `id="faq"`, "<!--faq:",
		"about.cta.subtitle", "about.cta.ownFiles", "about.cta.dropFiles", "tool.related.title", "tool.related.subtitle",
		"querySelector('.dropzone')"} {
		if strings.Contains(out, s) {
			t.Errorf("%s rendered", s)
		}
	}
	for _, s := range []string{`id="how"`, "tool.exampleVideoDownloader.about.steps.title", `id="related-tools"`,
		"tool.related.more", `href="/other-video-downloader"`, "about.cta.title", "about.cta.post", "about.cta.button",
		"window.scrollTo({top:0"} {
		if !strings.Contains(out, s) {
			t.Errorf("no %s", s)
		}
	}
	if out := render(nil); strings.Contains(out, `id="related-tools"`) || strings.Contains(out, "tool.related.more") {
		t.Error("no other platform on the list: a related section rendered")
	}
}

// TestOwnContentLineOnPlatformPagesOnly: every page about a platform's posts
// ends with the line that it is a tool for one's own content, linking the
// clause of the terms that says so (§12.6, #own-content) -- an anchor the
// terms have. No other page carries it: the home page, the static tool pages
// and the page about one's own files speak of other things.
func TestOwnContentLineOnPlatformPagesOnly(t *testing.T) {
	saved := slices.Clone(hc.Tools)
	t.Cleanup(func() { hc.Tools = saved })
	hc.AddPlatformPages([]platforms.Site{{Name: "example", Label: "Example", Slug: "example-video-downloader"}},
		func(string) bool { return true }, func(string, string, map[string]any) error { return nil })
	funcs := aboutPageFuncs()
	funcs["tpHTML"] = func(lang, key string, args ...interface{}) template.HTML {
		return template.HTML(key + fmt.Sprint(args))
	}
	tpl := parseAboutTemplates(t, funcs, "../../templates/partials/about.html", "../../templates/partials/about/*.html")
	const line = `data-own-content>about.ownContent[TermsURL /legal/tos#own-content]</p>`
	pages := map[string]*hc.Tool{"home": nil}
	for i := range hc.Tools {
		pages[hc.Tools[i].Url] = &hc.Tools[i]
	}
	for name, tool := range pages {
		instruction := ""
		if tool != nil {
			instruction = tool.Url
		}
		var buf bytes.Buffer
		if err := tpl.ExecuteTemplate(&buf, "about", map[string]interface{}{
			"Lang": "en",
			"Data": map[string]interface{}{"Tool": tool, "Instruction": instruction},
		}); err != nil {
			t.Fatalf("%s: render about: %v", name, err)
		}
		want := tool != nil && tool.Platform != ""
		if got := strings.Count(buf.String(), line); got != map[bool]int{true: 1, false: 0}[want] {
			t.Errorf("%s: the own-content line %d times, want it %v", name, got, want)
		}
		if !want && strings.Contains(buf.String(), "about.ownContent") {
			t.Errorf("%s: about.ownContent rendered", name)
		}
	}
	tos, err := os.ReadFile("../../templates/views/legal/tos.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tos), `<p id="own-content"`) {
		t.Error("the line links #own-content, the terms have no such anchor")
	}
}
