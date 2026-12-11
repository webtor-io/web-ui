package resource

import (
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/webtor-io/web-ui/services/api"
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
	poster := regexp.MustCompile(`<div class="col-\[1/2\] row-start-1 sm:row-\[1/4\] ([^"]*)">`)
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

// The resource header on a phone, both headers (owner, 2026-12-11): beside
// the poster only the title and its short meta; the description, the actions
// (one wrapping row) and the status under the poster at full width, in that
// order. The title block is display: contents below sm, so its head and the
// description are grid items of their own; from sm it is one cell again and
// every cell keeps today's place.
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
	grid := tree.find(func(e *markupNode) bool { return hasClass(e.class(), "grid-cols-[100px_minmax(0,1fr)]") })
	if grid == nil {
		t.Fatalf("%s: no header grid", name)
	}
	isDesc := func(e *markupNode) bool {
		return strings.Contains(e.attrs, "data-plot-clamp") || hasClass(e.class(), "space-y-1")
	}
	poster := grid.kid(func(e *markupNode) bool { return hasClass(e.class(), "aspect-[2/3]") })
	title := grid.kid(byTag("h1"))
	status := grid.kid(byAttr(`id="torrent-status"`))
	actions := grid.kid(byAttr(`id="library-button"`))
	if poster != 0 || title != 1 || status != 2 || actions != 3 || len(grid.kids) != 4 {
		t.Fatalf("%s: grid cells poster %d, title %d, status %d, actions %d of %d; want 0..3 of 4", name, poster, title, status, actions, len(grid.kids))
	}

	// One row beside the title: spanning two, it left a column under itself.
	if c := grid.kids[poster].class(); !hasClass(c, "row-start-1") || !hasClass(c, "sm:row-[1/4]") || hasClass(c, "row-[1/3]") {
		t.Errorf("%s: poster %q, want row-start-1 sm:row-[1/4]", name, c)
	}

	block := grid.kids[title]
	if c := block.class(); !hasClass(c, "max-sm:contents") || !hasClass(c, "col-[2/3]") || !hasClass(c, "row-start-1") {
		t.Errorf("%s: title block %q, want max-sm:contents col-[2/3] row-start-1", name, c)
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

	if c := grid.kids[actions].class(); !hasClass(c, "col-[1/-1]") || !hasClass(c, "sm:col-[2/3]") || !hasClass(c, "sm:row-start-3") || unprefixedRow(c) {
		t.Errorf("%s: actions %q, want col-[1/-1] sm:col-[2/3] sm:row-start-3 and no row below sm", name, c)
	}
	if row := grid.kids[actions].kids[0].class(); !hasClass(row, "flex") || !hasClass(row, "flex-wrap") || hasClass(row, "flex-col") {
		t.Errorf("%s: action row %q, want one wrapping row (flex flex-wrap, no flex-col)", name, row)
	}
	// Before the actions in the markup (as from sm), after them below sm.
	if c := grid.kids[status].class(); !hasClass(c, "col-[1/-1]") || !hasClass(c, "max-sm:order-last") || !hasClass(c, "sm:col-[2/3]") || !hasClass(c, "sm:row-start-2") || unprefixedRow(c) {
		t.Errorf("%s: status %q, want col-[1/-1] max-sm:order-last sm:col-[2/3] sm:row-start-2 and no row below sm", name, c)
	}
}

// From sm the title block is one cell, and the head's last margin is dropped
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
