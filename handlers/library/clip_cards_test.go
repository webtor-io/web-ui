package library

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/vault"
	"github.com/webtor-io/web-ui/services/web"
)

var (
	// clipLayerRe finds a clip card's picture layer: the blurred backdrop
	// and the contained picture, each its URL, the second its alt; then
	// whatever else the layer holds (the 18+).
	clipLayerRe = regexp.MustCompile(`(?s)<div class="absolute inset-0">\s*` +
		`<img src="([^"]+)" alt="" aria-hidden="true" loading="lazy" class="absolute inset-0 size-full object-cover scale-150 blur-lg brightness-50 saturate-150">\s*` +
		`<img src="([^"]+)" alt="([^"]*)" loading="lazy" onerror="this.parentElement.remove\(\)" class="absolute inset-0 size-full object-contain [^"]*">` +
		`(.*?)</div>\s*(?:<span class="absolute bottom-2|</figure>)`)
	// clipMetaRe finds a clip card's meta line: host left, time right.
	clipMetaRe        = regexp.MustCompile(`<div class="flex flex-wrap justify-between items-center gap-x-2 mt-1.5 text-xs text-w-muted">\s*<span class="truncate">([^<]*)</span>\s*<span class="shrink-0">([^<]*)</span>`)
	clipPlaceholderRe = regexp.MustCompile(`<div class="absolute inset-0 p-3 bg-gradient-to-br [^"]*">\s*<div class="text-center font-bold text-lg line-clamp-3 break-words drop-shadow-sm">`)
	clipBadgeRe       = regexp.MustCompile(`<div class="w-adult-badge absolute inset-0 z-10 grid place-items-center pointer-events-none" data-resource-id="([^"]+)">\s*<span class="badge badge-lg [^"]*pointer-events-auto[^"]*">18\+</span>`)
)

func clipsPage(t *testing.T, showAdult bool, states map[string]vault.PledgeState, items ...any) string {
	t.Helper()
	data := &IndexData{Args: &shared.IndexArgs{Section: shared.SectionTypeClips}, Items: items, Counts: models.LibraryCounts{All: len(items), Links: len(items), Clips: len(items)}, Vault: states}
	return render(t, withUploads(parseLibrary(t), true), `{{ template "main" . }}`, &web.Context{Lang: "en", Path: "/lib/clips", Data: data, UserSettings: &models.UserSettings{ShowAdult: showAdult}})
}

// The Clips tab is cards in the Movies tab's frame and grid, not rows: a
// picture contained over a blurred copy of itself (one URL), only where the
// list found one, which removes itself, backdrop and all, when it fails; the
// clip's name without the extension, its host and the time it was added; the
// Vault mark and the select box as a movie card's; no watched or rating
// badge, which want a video id a clip has not.
func TestLibraryClipCards(t *testing.T) {
	added := time.Now().Add(-90 * time.Minute)
	const (
		adult     = "a71016d624820000000000000000000000000003"
		noPicture = "a71016d624820000000000000000000000000004"
	)
	isAdult := &models.ResourceMetadata{IsAdult: true}
	items := []any{
		&models.Library{ResourceID: testClip, CreatedAt: added, HasPicture: true, Torrent: &models.TorrentResource{Name: "A walk in the park.mp4", LinkKind: models.LinkKindClip, LinkHost: "video.example"}},
		&models.Library{ResourceID: adult, CreatedAt: added, HasPicture: true, ResourceMetadata: isAdult, Torrent: &models.TorrentResource{Name: "Night.mp4", LinkKind: models.LinkKindClip, LinkHost: "clips.example"}},
		// No picture and no host yet; adult, with nothing blurred to label.
		&models.Library{ResourceID: noPicture, CreatedAt: added, ResourceMetadata: isAdult, Torrent: &models.TorrentResource{Name: "Untitled.webm", LinkKind: models.LinkKindClip}},
	}
	states := map[string]vault.PledgeState{testClip: vault.PledgeSaved}
	out := clipsPage(t, false, states, items...)

	if !strings.Contains(out, `id="list" data-async-layout="{{ template &#34;library/clip_list&#34; (withContext $ .Data) }}"`) {
		t.Error("no clip_list layout on the list")
	}
	if n := strings.Count(out, `<div class="w-card-frame">`); n != 3 {
		t.Errorf("%d cards, want 3", n)
	}
	if !strings.Contains(out, `<div class="isolate grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 gap-4">`) {
		t.Error("cards not in the movie cards' isolated grid")
	}
	if got := rowIcons(t, out); len(got) != 0 || metaRe.MatchString(out) {
		t.Errorf("rows in the Clips tab: slots %v", got)
	}

	// Pictures: two of one URL in one layer, the contained one's failure
	// removes the layer; blurred (the default route) to a user who did not
	// opt in, the 18+ in the layer, a button.
	var ids []string
	for _, m := range clipLayerRe.FindAllStringSubmatch(out, -1) {
		if m[1] != m[2] {
			t.Errorf("backdrop %s, picture %s: two URLs", m[1], m[2])
		}
		ids = append(ids, strings.TrimSuffix(strings.TrimPrefix(m[2], "/lib/poster/"), "/240.jpg"))
		if b := clipBadgeRe.FindStringSubmatch(m[4]); (b != nil) != (m[2] == "/lib/poster/"+adult+"/240.jpg") || (b != nil && b[1] != adult) {
			t.Errorf("%s: 18+ %v", m[2], b)
		}
	}
	if want := []string{testClip, adult}; !reflect.DeepEqual(ids, want) {
		t.Errorf("picture layers of %v, want %v", ids, want)
	}
	if n := strings.Count(out, "<img "); n != 4 {
		t.Errorf("%d images, want two per picture", n)
	}
	if n := strings.Count(out, ">18+<"); n != 1 {
		t.Errorf("%d 18+, want the blurred picture's alone", n)
	}

	// Name, host, time.
	for _, want := range []string{`title="A walk in the park">A walk in the park</h3>`, `alt="A walk in the park"`, `title="Untitled">Untitled</h3>`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s", want)
		}
	}
	if strings.Contains(out, ".mp4") || strings.Contains(out, ".webm") {
		t.Error("a clip's name keeps the file's extension")
	}
	// The placeholder's name breaks where it has no space (a file name, run-on
	// hashtags): line-clamp-3 alone cut it mid-glyph at the frame's edge. No
	// padding on the clamped name, which would show a 4th line's top in it.
	if n := len(clipPlaceholderRe.FindAllString(out, -1)); n != 3 {
		t.Errorf("%d placeholder names that break, unpadded, want one per card", n)
	}
	var meta [][2]string
	for _, m := range clipMetaRe.FindAllStringSubmatch(out, -1) {
		meta = append(meta, [2]string{m[1], m[2]})
	}
	if want := [][2]string{{"video.example", "1 hour ago"}, {"clips.example", "1 hour ago"}, {"", "1 hour ago"}}; !reflect.DeepEqual(meta, want) {
		t.Errorf("meta lines %q, want %q", meta, want)
	}

	// Vault mark in the corner, select box per card, no movie badges.
	if got, want := marks(out), []string{"saved text-w-purpleL Vault: Saved|Vault: Saved/layers"}; !reflect.DeepEqual(got, want) {
		t.Errorf("marks %q, want %q", got, want)
	}
	if n := strings.Count(out, `<span class="absolute bottom-2 right-2 z-10 grid place-items-center size-7 rounded-full bg-black/70"><span class="w-vault-mark`); n != 1 {
		t.Errorf("%d marks on a round in the corner, want 1", n)
	}
	for id, name := range map[string]string{testClip: "A walk in the park", adult: "Night", noPicture: "Untitled"} {
		if want := `<input type="checkbox" class="js-bulk-box checkbox absolute top-2 left-2 bg-base-100/80 border-white/70" value="` + id + `" aria-label="` + name + `" />`; !strings.Contains(out, want) {
			t.Errorf("no select box %s", want)
		}
		if want := `href="/` + id + `" data-async-target="main" class="group flex flex-1"`; !strings.Contains(out, want) {
			t.Errorf("no link %s", want)
		}
	}
	for _, no := range []string{"w-card-badge", `name="rate-form"`, `/mark"`, `/unmark"`, "w-card-stars"} {
		if strings.Contains(out, no) {
			t.Errorf("a clip card has %s", no)
		}
	}

	// A user who opted in: both images unblurred, no 18+.
	out = clipsPage(t, true, nil, items...)
	if n := strings.Count(out, `src="/lib/poster/raw/`+adult+`/240.jpg"`); n != 2 || strings.Contains(out, ">18+<") {
		t.Errorf("opted in: %d raw images, want 2, and no 18+", n)
	}

	// The same clip is a row in Links and All.
	for _, s := range []shared.SectionType{shared.SectionTypeLinks, shared.SectionTypeAll} {
		out := libraryPage(t, s, models.LibraryCounts{All: 1, Links: 1, Clips: 1}, items[0])
		if got := rowIcons(t, out); !reflect.DeepEqual(got, []string{"post"}) || strings.Contains(out, "w-card-frame") {
			t.Errorf("%s: slots %v, want the clip's row and no card", s, got)
		}
	}
}
