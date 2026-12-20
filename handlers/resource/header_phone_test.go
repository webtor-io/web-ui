package resource

import (
	"html/template"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/enrich"
)

// hasClass: the class attribute value cls carries the class c.
func hasClass(cls, c string) bool {
	return strings.Contains(" "+cls+" ", " "+c+" ")
}

// The resource header on a phone (2026-12-11 audit), both headers -- the
// plain one and the enriched one:
//   - the poster keeps its 2:3 (self-start): stretched to the rows it spans,
//     object-cover cut the art to a 1:3 strip;
//   - the title takes three lines below sm, not two: a 32-character name lost
//     its last word in the ~215 px column;
//   - every action of the row is 44 px tall below sm (btn-sm is 32).
func TestHeaderOnAPhone(t *testing.T) {
	tpl := resourceTemplates(t)
	enriched := intentPage("", true)
	enriched.Movie = creditsMovie("tt1")
	poster := regexp.MustCompile(`<div class="w-hdr-poster col-\[1/2\] row-start-1 ([^"]*)">`)
	h1 := regexp.MustCompile(`<h1 class="([^"]*)"`)
	actions := regexp.MustCompile(`<div class="([^"]*)">\s*<div id="pledge-button"`)
	for name, gd := range map[string]*GetData{"plain": intentPage("", true), "enriched": enriched} {
		gd.Vault = true
		main := execute(t, tpl, "main", pageContext("en", gd))
		if name == "enriched" && !strings.Contains(main, "Movie A") {
			t.Fatalf("%s: not the enriched header", name)
		}
		if m := poster.FindStringSubmatch(main); m == nil || !hasClass(m[1], "self-start") || hasClass(m[1], "self-stretch") || !hasClass(m[1], "aspect-[2/3]") {
			t.Errorf("%s: poster cell %q, want self-start and aspect-[2/3]", name, m)
		}
		if m := h1.FindStringSubmatch(main); m == nil || !hasClass(m[1], "line-clamp-2") || !hasClass(m[1], "max-sm:line-clamp-3") {
			t.Errorf("%s: h1 %q, want line-clamp-2 and max-sm:line-clamp-3", name, m)
		}
		if m := actions.FindStringSubmatch(main); m == nil || !hasClass(m[1], "max-sm:[&_.btn]:min-h-11") {
			t.Errorf("%s: action row %q, want max-sm:[&_.btn]:min-h-11", name, m)
		}
	}
}

// The watched / rate pair under the title is btn-sm below sm and btn-xs from
// it, as Discover's (StreamModal.jsx): 24 px was too small a tap on a phone.
// The partials need a signed-in viewer and enrichment to render, so the
// markup is read as it is written.
func TestWatchedRatePairOnAPhone(t *testing.T) {
	btn := regexp.MustCompile(`class="(btn [^"]*join-item[^"]*)"`)
	for _, f := range []string{"movie_button", "series_button", "rate_button"} {
		b, err := os.ReadFile("../../templates/partials/user_video_status/" + f + ".html")
		if err != nil {
			t.Fatal(err)
		}
		m := btn.FindAllStringSubmatch(string(b), -1)
		if len(m) != 2 {
			t.Fatalf("%s: %d buttons of the pair, want 2", f, len(m))
		}
		for _, c := range m {
			if !hasClass(c[1], "btn-sm") || !hasClass(c[1], "sm:btn-xs") || hasClass(c[1], "btn-xs") {
				t.Errorf("%s: %q, want btn-sm sm:btn-xs", f, c[1])
			}
		}
	}
}

// The file list's header on a phone: the path takes a row of its own and the
// archive buttons wrap under it -- beside "Select files" and "TAR [123 MB]"
// the folder was left as "/…" (2026-12-11 audit).
func TestListPathOwnRowOnAPhone(t *testing.T) {
	main := execute(t, resourceTemplates(t), "main", pageContext("en", intentPage("", true)))
	m := regexp.MustCompile(`js-list-card"[^>]*>\s*<div class="([^"]*)">\s*<div class="([^"]*)">`).FindStringSubmatch(main)
	if m == nil {
		t.Fatal("no breadcrumb row in the list card")
	}
	if !hasClass(m[1], "max-sm:flex-wrap") {
		t.Errorf("breadcrumb row %q: want max-sm:flex-wrap", m[1])
	}
	if !hasClass(m[2], "max-sm:basis-full") || !hasClass(m[2], "truncate") {
		t.Errorf("breadcrumb %q: want max-sm:basis-full (and truncate)", m[2])
	}
}

// markupNode is an element of rendered markup with the elements directly inside it.
type markupNode struct {
	name, attrs string
	kids        []*markupNode
}

var (
	markupTag     = regexp.MustCompile(`<(/?)([a-z][a-z0-9-]*)((?:[^>"]|"[^"]*")*?)(/?)>`)
	markupComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	markupClass   = regexp.MustCompile(`\bclass="([^"]*)"`)
	voidTag       = map[string]bool{"img": true, "input": true, "br": true, "hr": true, "meta": true, "link": true}
)

// markupTree is the element tree of s: enough of a parser for the pages these
// tests render (quoted attributes, no raw text elements).
func markupTree(s string) *markupNode {
	root := &markupNode{}
	stack := []*markupNode{root}
	for _, m := range markupTag.FindAllStringSubmatch(markupComment.ReplaceAllString(s, ""), -1) {
		if m[1] == "/" {
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == m[2] {
					stack = stack[:i]
					break
				}
			}
			continue
		}
		el := &markupNode{name: m[2], attrs: m[3]}
		top := stack[len(stack)-1]
		top.kids = append(top.kids, el)
		if !voidTag[m[2]] && m[4] != "/" {
			stack = append(stack, el)
		}
	}
	return root
}

func (e *markupNode) class() string {
	if m := markupClass.FindStringSubmatch(e.attrs); m != nil {
		return m[1]
	}
	return ""
}

// find is the first element under e, e included, that ok accepts.
func (e *markupNode) find(ok func(*markupNode) bool) *markupNode {
	if ok(e) {
		return e
	}
	for _, k := range e.kids {
		if f := k.find(ok); f != nil {
			return f
		}
	}
	return nil
}

// kid is the index of the child of e that holds an element ok accepts, -1 if none.
func (e *markupNode) kid(ok func(*markupNode) bool) int {
	for i, k := range e.kids {
		if k.find(ok) != nil {
			return i
		}
	}
	return -1
}

func byTag(name string) func(*markupNode) bool {
	return func(e *markupNode) bool { return e.name == name }
}

func byAttr(attr string) func(*markupNode) bool {
	return func(e *markupNode) bool { return strings.Contains(e.attrs, attr) }
}

// unprefixedRow: cls places its element on a row below sm, where the cell
// must be auto-placed under the one before it (no empty row when the
// description is missing).
func unprefixedRow(cls string) bool {
	for _, c := range strings.Fields(cls) {
		if strings.HasPrefix(c, "row-") {
			return true
		}
	}
	return false
}

// smGrid: cls has a grid class from sm, where the header's grid is
// style.css's (.w-hdr, the poster column) and such a class would set what
// that sets.
func smGrid(cls string) bool {
	for _, c := range strings.Fields(cls) {
		for _, p := range []string{"sm:grid-", "sm:row-", "sm:col-", "sm:gap-"} {
			if strings.HasPrefix(c, p) {
				return true
			}
		}
	}
	return false
}

// The resource header on a phone, both headers (owner, 2026-12-11): beside
// the poster only the title and its short meta; the description, the actions
// (one wrapping row) and the status under the poster at full width, in that
// order. The title block is display: contents below sm, so its head and the
// description are grid items of their own; so are the status and the actions,
// whose pair wrapper is display: contents there too. From sm (owner,
// 2026-12-20, "Column") the poster is a column and the pair one box at its
// bottom edge (style.css .w-hdr, .w-hdr-tail): as two boxes the actions
// jumped whenever the status grew.
func TestHeaderPhoneLayout(t *testing.T) {
	tpl := resourceTemplates(t)
	enriched := intentPage("", false)
	enriched.Movie = creditsMovie("tt1")
	enriched.Movie.MovieMetadata.VideoMetadata.Plot = "A plot long enough to be clamped."
	for name, gd := range map[string]*GetData{
		"plain":    clipPage(api.LinkKindClip, "A post.mp4", "the post's own words"),
		"enriched": enriched,
	} {
		t.Run(name, func(t *testing.T) { headerPhoneLayout(t, tpl, name, gd) })
	}
}

func headerPhoneLayout(t *testing.T, tpl *template.Template, name string, gd *GetData) {
	gd.Vault, gd.TorrentStatus = true, &TorrentStatus{State: "cached"}
	tree := markupTree(execute(t, tpl, "main", pageContext("en", gd)))
	grid := tree.find(func(e *markupNode) bool { return hasClass(e.class(), "w-hdr") })
	if grid == nil {
		t.Fatalf("%s: no header grid", name)
	}
	isDesc := func(e *markupNode) bool {
		return strings.Contains(e.attrs, "data-plot-clamp") || hasClass(e.class(), "space-y-1")
	}
	poster := grid.kid(func(e *markupNode) bool { return hasClass(e.class(), "aspect-[2/3]") })
	title := grid.kid(byTag("h1"))
	pair := grid.kid(byAttr(`id="library-button"`))
	if poster != 0 || title != 1 || pair != 2 || len(grid.kids) != 3 {
		t.Fatalf("%s: header holds poster %d, title %d, status+actions %d of %d; want 0..2 of 3", name, poster, title, pair, len(grid.kids))
	}
	wrap := grid.kids[pair]
	status := wrap.kid(byAttr(`id="torrent-status"`))
	actions := wrap.kid(byAttr(`id="library-button"`))
	if status != 0 || actions != 1 || len(wrap.kids) != 2 {
		t.Fatalf("%s: the pair holds status %d, actions %d of %d; want 0..1 of 2", name, status, actions, len(wrap.kids))
	}
	// No box below sm (the two are grid items there, order-last works); from
	// sm one box, the poster column's tail, whatever the status does later.
	if c := wrap.class(); !hasClass(c, "w-hdr-tail") || !hasClass(c, "max-sm:contents") || !hasClass(c, "sm:flow-root") || !hasClass(c, "sm:space-y-3") || unprefixedRow(c) || smGrid(c) {
		t.Errorf("%s: status+actions wrapper %q, want w-hdr-tail max-sm:contents sm:flow-root sm:space-y-3", name, c)
	}

	// The phone's grid is max-sm: only -- from sm style.css lays the header
	// out, and a utility setting the same property would fight it.
	for _, want := range []string{"grid", "max-sm:grid-cols-[100px_minmax(0,1fr)]", "max-sm:gap-x-3", "max-sm:gap-y-3.5"} {
		if c := grid.class(); !hasClass(c, want) || smGrid(c) {
			t.Errorf("%s: header %q, want %s and no grid class from sm", name, c, want)
		}
	}
	for _, old := range []string{"grid-cols-[100px_minmax(0,1fr)]", "gap-x-3", "gap-y-3.5", "sm:flow-root", "sm:-mb-3"} {
		if hasClass(grid.class(), old) {
			t.Errorf("%s: header %q has %s", name, grid.class(), old)
		}
	}
	// One row beside the title on a phone: spanning two, it left a column
	// under itself. From sm style.css spans it over the tail's row too.
	if c := grid.kids[poster].class(); !hasClass(c, "w-hdr-poster") || !hasClass(c, "row-start-1") || hasClass(c, "row-[1/3]") || smGrid(c) {
		t.Errorf("%s: poster %q, want w-hdr-poster row-start-1 and no grid class from sm", name, c)
	}
	for _, old := range []string{"sm:float-left", "sm:w-[140px]", "border", "shadow-lg"} {
		if hasClass(grid.kids[poster].class(), old) {
			t.Errorf("%s: poster %q has %s (the float and the old frame)", name, grid.kids[poster].class(), old)
		}
	}

	block := grid.kids[title]
	// From sm the 12 px before the pair is the tail's top margin (style.css).
	if c := block.class(); !hasClass(c, "max-sm:contents") || !hasClass(c, "col-[2/3]") || !hasClass(c, "row-start-1") || hasClass(c, "sm:pb-3") || smGrid(c) {
		t.Errorf("%s: title block %q, want max-sm:contents col-[2/3] row-start-1, no sm:pb-3 and no grid class from sm", name, c)
	}
	head, desc := block.kid(byTag("h1")), block.kid(isDesc)
	if head != 0 || desc != 1 || len(block.kids) != 2 {
		t.Fatalf("%s: title block holds head %d, description %d of %d; want the description beside the head, not in it", name, head, desc, len(block.kids))
	}
	if c := block.kids[head].class(); !hasClass(c, "col-[2/3]") || !hasClass(c, "row-start-1") {
		t.Errorf("%s: title head %q, want col-[2/3] row-start-1", name, c)
	}
	if c := block.kids[desc].class(); !hasClass(c, "col-[1/-1]") || unprefixedRow(c) {
		t.Errorf("%s: description %q, want col-[1/-1] and no row below sm", name, c)
	}

	// The pair's own gap is the wrapper's space-y-3: a top padding here would
	// add 12 px to the title block's when there is no status.
	if c := wrap.kids[actions].class(); !hasClass(c, "col-[1/-1]") || hasClass(c, "sm:pb-3") || hasClass(c, "sm:py-3") || hasClass(c, "sm:pt-3") || unprefixedRow(c) || smGrid(c) {
		t.Errorf("%s: actions %q, want col-[1/-1] (no top or bottom padding), no row below sm and no grid class from sm", name, c)
	}
	if row := wrap.kids[actions].kids[0].class(); !hasClass(row, "flex") || !hasClass(row, "flex-wrap") || hasClass(row, "flex-col") {
		t.Errorf("%s: action row %q, want one wrapping row (flex flex-wrap, no flex-col)", name, row)
	}
	// Before the actions in the markup (as from sm), after them below sm.
	if c := wrap.kids[status].class(); !hasClass(c, "col-[1/-1]") || !hasClass(c, "max-sm:order-last") || !hasClass(c, "pt-3") || !hasClass(c, "sm:pt-0") || unprefixedRow(c) || smGrid(c) {
		t.Errorf("%s: status %q, want col-[1/-1] max-sm:order-last pt-3 sm:pt-0, no row below sm and no grid class from sm", name, c)
	}
}

// From sm the title block is one block, and the head's last margin is dropped
// where the block's own last-child rule used to drop it: when no description
// follows (enriched-nodesc at 640/800/1280 px moved by the pair's mb-3
// without it).
func TestHeaderHeadKeepsTheLastMarginRule(t *testing.T) {
	gd := intentPage("", false)
	gd.Movie = creditsMovie("tt1")
	tree := markupTree(execute(t, resourceTemplates(t), "main", pageContext("en", gd)))
	block := tree.find(func(e *markupNode) bool { return hasClass(e.class(), "max-sm:contents") })
	if block == nil || len(block.kids) != 1 {
		t.Fatal("no title block holding the head alone")
	}
	if c := block.kids[0].class(); !hasClass(c, "[&:last-child>*:last-child]:mb-0") || !hasClass(c, "max-sm:[&>*:last-child]:mb-0") {
		t.Errorf("enriched head %q: want [&:last-child>*:last-child]:mb-0 and max-sm:[&>*:last-child]:mb-0", c)
	}
}

// From sm the poster's width is a tier the template picks from what stands
// beside it (owner, 2026-12-20, "Column"): credits 152px with the status and
// actions under both columns, a description only 152px with them beside it,
// neither 124px (style.css .w-hdr, one layout at every width from sm). The
// same data that renders those blocks picks it -- credits are a signed-in
// viewer's and never an adult torrent's, so one title's tier differs between
// viewers -- and each tier class is one style.css declares.
func TestHeaderPosterTier(t *testing.T) {
	tpl := resourceTemplates(t)
	enriched := func(plot string, cr *enrich.Credits) *GetData {
		gd := intentPage("", false)
		gd.Movie = creditsMovie("tt1")
		gd.Movie.MovieMetadata.VideoMetadata.Plot = plot
		gd.Credits = cr
		return gd
	}
	cast := &enrich.Credits{Cast: []enrich.CastMember{{Name: "Actor A"}}}
	for _, c := range []struct {
		name string
		gd   *GetData
		want string
	}{
		{"credits and plot", enriched("A plot.", cast), "w-hdr--credits"},
		{"credits, no plot", enriched("", &enrich.Credits{Directors: []string{"Director A"}}), "w-hdr--credits"},
		{"plot only", enriched("A plot.", nil), "w-hdr--plot"},
		{"no credits found", enriched("A plot.", &enrich.Credits{}), "w-hdr--plot"},
		{"neither", enriched("", nil), ""},
		{"a clip's description", clipPage(api.LinkKindClip, "A post.mp4", "the post's own words"), "w-hdr--plot"},
		{"a torrent", intentPage("", false), ""},
	} {
		hdr := markupTree(execute(t, tpl, "main", pageContext("en", c.gd))).find(func(e *markupNode) bool { return hasClass(e.class(), "w-hdr") })
		if hdr == nil {
			t.Fatalf("%s: no header", c.name)
		}
		got := ""
		for _, tier := range []string{"w-hdr--credits", "w-hdr--plot"} {
			if hasClass(hdr.class(), tier) {
				got += " " + tier
			}
		}
		if strings.TrimSpace(got) != c.want {
			t.Errorf("%s: header %q, want tier %q", c.name, hdr.class(), c.want)
		}
	}
	css, err := os.ReadFile("../../assets/src/styles/style.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, tier := range []string{"w-hdr--credits", "w-hdr--plot"} {
		if !regexp.MustCompile(`\.` + tier + `\s*[,{]`).Match(css) {
			t.Errorf("style.css declares no .%s rule", tier)
		}
	}
}

// The poster's title card, both headers: the padding is its wrapper's, not
// the clamped line's -- WebKit drew the next line into a clamped element's
// padding, half cut (2026-12-20). And the 18+ badge is above the poster's
// seat shade (style.css .w-hdr-poster::after, z-index 1), so no overlay
// ever dims it or takes its click.
func TestHeaderPosterTitleCardAndBadge(t *testing.T) {
	tpl := resourceTemplates(t)
	enriched := intentPage("", false)
	enriched.Movie = creditsMovie("tt1")
	for name, gd := range map[string]*GetData{"plain": intentPage("", false), "enriched": enriched} {
		gd.ResourceMetadata = &models.ResourceMetadata{IsAdult: true}
		tree := markupTree(execute(t, tpl, "main", pageContext("en", gd)))
		poster := tree.find(func(e *markupNode) bool { return hasClass(e.class(), "w-hdr-poster") })
		if poster == nil || len(poster.kids) == 0 {
			t.Fatalf("%s: no poster", name)
		}
		card := poster.kids[0]
		clamped := card.find(func(e *markupNode) bool { return hasClass(e.class(), "line-clamp-4") })
		if clamped == nil || !hasClass(card.class(), "p-2.5") {
			t.Errorf("%s: title card %q, want p-2.5 and a line-clamp-4 line in it", name, card.class())
		} else {
			for _, c := range strings.Fields(clamped.class()) {
				if c = c[strings.LastIndex(c, ":")+1:]; strings.HasPrefix(c, "p-") || (len(c) > 2 && c[0] == 'p' && strings.Contains("xytblrse", c[1:2]) && c[2] == '-') {
					t.Errorf("%s: clamped title %q has padding %s", name, clamped.class(), c)
				}
			}
		}
		badge := poster.find(func(e *markupNode) bool { return hasClass(e.class(), "w-adult-badge") })
		if badge == nil || !hasClass(badge.class(), "z-2") {
			t.Errorf("%s: 18+ badge %v, want z-2", name, badge)
		}
	}
}

// The poster's glare cap (style.css .w-hdr-poster img): the page carries the
// #w-hdr-cap filter once, whichever header it renders, and style.css points
// the picture at it. A missing filter leaves the picture uncapped with no
// error anywhere. Each channel's two slopes are 255/cap and cap/255, cap
// rgb(230 224 214): a pair that does not multiply to 1 brightens or dims the
// whole picture instead of capping its brightest pixels.
func TestHeaderPosterCapFilter(t *testing.T) {
	tpl := resourceTemplates(t)
	enriched := intentPage("", false)
	enriched.Movie = creditsMovie("tt1")
	slope := regexp.MustCompile(`<feFunc([RGB]) type="linear" slope="([0-9.]+)"/>`)
	for name, gd := range map[string]*GetData{"plain": intentPage("", false), "enriched": enriched} {
		page := execute(t, tpl, "main", pageContext("en", gd))
		if n := strings.Count(page, `<filter id="w-hdr-cap" color-interpolation-filters="sRGB">`); n != 1 {
			t.Errorf("%s: %d #w-hdr-cap filters in sRGB, want 1", name, n)
		}
		got := map[string][]float64{}
		for _, m := range slope.FindAllStringSubmatch(page, -1) {
			v, err := strconv.ParseFloat(m[2], 64)
			if err != nil {
				t.Fatal(err)
			}
			got[m[1]] = append(got[m[1]], v)
		}
		for ch, c := range map[string]float64{"R": 230, "G": 224, "B": 214} {
			s := got[ch]
			if len(s) != 2 || math.Abs(s[0]-255/c) > 1e-4 || math.Abs(s[1]-c/255) > 1e-4 {
				t.Errorf("%s: %s slopes %v, want [255/%v %v/255]", name, ch, s, c, c)
			}
		}
	}
	css, err := os.ReadFile("../../assets/src/styles/style.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\.w-hdr-poster img \{\s*filter: url\(#w-hdr-cap\);`).Match(css) {
		t.Error("style.css: no `.w-hdr-poster img { filter: url(#w-hdr-cap); }`")
	}
}
