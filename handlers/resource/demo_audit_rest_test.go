package resource

import (
	"os"
	"regexp"
	"strings"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/api"
	sv "github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/onboarding"
	w "github.com/webtor-io/web-ui/services/web"
)

// The 2026-12 demo audit, the rest: what the resource page draws for it.

// A video's card carries the player's slow-start card (Player.jsx draws it
// inside the player at its verdict): "taking long", the file's download with
// its size, Watch again and the report form -- buttons that submit the card's
// own forms, so each one's form must be there by its id. A <template>: inert,
// never drawn under the player. Not for an image: no player.
func TestSlowStartCard(t *testing.T) {
	tpl := resourceTemplates(t)
	for _, c := range []struct {
		format ra.MediaFormat
		want   bool
	}{{ra.Video, true}, {ra.Audio, true}, {ra.Image, false}} {
		gd := intentPage("", false)
		gd.Item.MediaFormat = c.format
		out := execute(t, tpl, "file", pageContext("ru", gd))
		box := between(out, `data-slow-start`, `</template>`)
		if (box != "") != c.want {
			t.Errorf("%q: box %v, want %v", c.format, box != "", c.want)
			continue
		}
		if !c.want {
			continue
		}
		for _, form := range []string{"form-download-item-mp4", "form-stream-item-mp4"} {
			if !strings.Contains(box, `form="`+form+`"`) {
				t.Errorf("%q: no button for %s", c.format, form)
			}
			if !strings.Contains(out, `id="`+form+`"`) {
				t.Errorf("%q: the box submits %s, and no form has that id", c.format, form)
			}
		}
		for _, want := range []string{
			`data-slow-title="slow">Воспроизведение долго не начинается</p>`,
			// Red (player.css): the start that could not happen.
			`class="wt-page-card-text wt-page-card-text--failed" data-slow-title="failed">Не удалось начать воспроизведение в браузере</p>`,
			// helpers.Bytes: a no-break space between the number and the unit.
			">Скачать [123\u00a0MB]</button>",
			`>Попробовать ещё раз</button>`,
			`href="/ru/support?cause=2&infohash=` + intentHash + `&filename=` + gd.Resource.Name + `"`,
			`>Сообщить о проблеме</a>`,
		} {
			if !strings.Contains(box, want) {
				t.Errorf("%q: the box has no %q:\n%s", c.format, want, box)
			}
		}
		asyncLinks(t, string(c.format), box, 1)
		if !strings.Contains(out, `<template data-slow-start>`) {
			t.Errorf("%q: the card is not an inert <template>", c.format)
		}
		// One glass button, as in every player overlay (gallery,
		// 2026-12-12): Download, the way out for both verdicts and for
		// audio; Try again and Report are ghosts.
		if n := strings.Count(box, "wt-resume-btn--primary"); n != 1 {
			t.Errorf("%q: %d glass buttons, want 1:\n%s", c.format, n, box)
		}
		for action, kind := range map[string]string{"download": "primary", "retry": "ghost", "report": "ghost"} {
			if !regexp.MustCompile(`class="wt-resume-btn wt-resume-btn--` + kind + `"[^>]*data-umami-event-action="` + action + `"`).MatchString(box) {
				t.Errorf("%q: %s is not the card's %s button:\n%s", c.format, action, kind, box)
			}
		}
	}
}

// A demo item's clip ends on its card, drawn inside the player (Player.jsx):
// the visitor's own link on the home page, Watch again, and a guest's
// sign-in. Nothing on any other page.
func TestDemoEndCard(t *testing.T) {
	tpl := resourceTemplates(t)
	gd := intentPage("", false)
	if out := execute(t, tpl, "file", pageContext("ru", gd)); strings.Contains(out, "data-demo-end") {
		t.Error("a page that is no demo has the card")
	}
	gd.Demo = &sv.DemoExample{Kind: "file", ID: intentHash}
	guest := pageContext("ru", gd)
	guest.Path = "/" + intentHash
	page := execute(t, tpl, "file", guest)
	if !strings.Contains(page, ` data-end-kind="demo">`) {
		t.Error("the file card does not say it ends as a demo")
	}
	// A demo's card is the same in both groups, whatever the next step is.
	gd.NextVideoEnd = onboarding.NextSteps{Main: &onboarding.Step{Key: onboarding.StepSave}}
	for _, arm := range []string{nextstep.ArmTreatment, nextstep.ArmControl} {
		guest.Arm = arm
		if execute(t, tpl, "file", guest) != page {
			t.Errorf("%s: the arm or a next step changed a demo's card", arm)
		}
	}
	out := between(page, "<template data-demo-end", "</template>")
	if n := strings.Count(out, `data-umami-event="demo-end" data-umami-event-kind="demo"`); n != 3 {
		t.Errorf("guest: %d events of kind demo, want 3:\n%s", n, out)
	}
	for _, want := range []string{`href="/ru/"`, `>Попробуйте свою ссылку</a>`, `data-demo-replay`, `data-umami-event-action="replay">Посмотреть ещё раз</button>`,
		`href="/ru/login?from=demo-end&return-url=%2fru%2f` + intentHash + `"`, `>Войти</a>`} {
		if !strings.Contains(out, want) {
			t.Errorf("guest: no %q in\n%s", want, out)
		}
	}
	// The player binds what it draws (BufferingLabel.jsx PageCardHTML): each
	// link navigates as the page's do -- a plain one reloaded the page.
	asyncLinks(t, "guest", out, 2)
	user := pageContext("ru", gd)
	user.User = signedIn
	out = between(execute(t, tpl, "file", user), "<template data-demo-end", "</template>")
	if n := strings.Count(out, `data-umami-event="demo-end" data-umami-event-kind="demo"`); n != 2 {
		t.Errorf("signed in: %d events of kind demo, want 2:\n%s", n, out)
	}
	if !strings.Contains(out, "Попробуйте свою ссылку") || !strings.Contains(out, "data-demo-replay") || strings.Contains(out, "/login") {
		t.Errorf("signed in: the own link, Watch again and no sign-in, got\n%s", out)
	}
}

// asyncLinks: the card's want links, each an async navigation of the page's
// main (lib/async.js), as every link of the page that leads to another page.
func asyncLinks(t *testing.T, name, card string, want int) {
	t.Helper()
	links := regexp.MustCompile(`<a [^>]*>`).FindAllString(card, -1)
	if len(links) != want {
		t.Errorf("%s: %d links, want %d:\n%s", name, len(links), want, card)
	}
	for _, a := range links {
		if !strings.Contains(a, `data-async-target="main"`) {
			t.Errorf("%s: a link that reloads the page: %s", name, a)
		}
	}
}

// The file cards assets/src/js/lib/player/Player.wiring.test.js mounts its
// player in: the player finds its cards there (Player.jsx pageCard). Committed,
// because `npm test` must not need a Go toolchain; generated, because a
// hand-written card would keep passing after the template changed. A clip of
// no name of its own.
const playerCardFixtureRegen = `UPDATE_FIXTURES=1 go test ` +
	`-ldflags '-X google.golang.org/protobuf/reflect/protoregistry.conflictPolicy=ignore' ` +
	`./handlers/resource/ -run TestPlayerCardFixturesAreCurrent`

func TestPlayerCardFixturesAreCurrent(t *testing.T) {
	tpl := resourceTemplates(t)
	page := func(demo, user bool, next *onboarding.Step) *w.Context {
		gd := intentPage("", false)
		gd.Resource.Name = "Clip"
		gd.Item.Name, gd.Item.PathStr = "clip.mp4", "/Clip/clip.mp4"
		if demo {
			gd.Demo = &sv.DemoExample{Kind: "file", ID: intentHash}
		}
		gd.NextVideoEnd = onboarding.NextSteps{Main: next}
		ctx := pageContext("en", gd)
		ctx.Path, ctx.Arm = "/"+intentHash, nextstep.ArmTreatment
		if user {
			ctx.User = signedIn
		}
		return ctx
	}
	save := &onboarding.Step{Key: onboarding.StepSave}
	episode := page(false, false, save)
	season, first, second, path, rest := int16(1), int16(1), int16(2), "/Clip/clip.mp4", "/Clip/clip2.mp4"
	episode.Data.(*GetData).Series = &models.Series{Episodes: []*models.Episode{
		{Season: &season, Episode: &first, Path: &path}, {Season: &season, Episode: &second, Path: &rest},
	}}
	for name, ctx := range map[string]*w.Context{
		"plain":         page(false, false, nil),
		"demo-guest":    page(true, false, nil),
		"demo-user":     page(true, true, nil),
		"film-guest":    page(false, false, save),
		"film-user":     page(false, true, save),
		"film-signin":   page(false, false, &onboarding.Step{Key: onboarding.StepSignIn}),
		"episode-guest": episode,
	} {
		got := "<!-- Generated by handlers/resource TestPlayerCardFixturesAreCurrent — do not edit.\n     " + playerCardFixtureRegen + " -->\n" +
			execute(t, tpl, "file", ctx)
		path := "../../assets/src/js/lib/player/__fixtures__/file-card-" + name + ".html"
		if os.Getenv("UPDATE_FIXTURES") != "" {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v — generate it with:\n\n    %s", name, err, playerCardFixtureRegen)
		}
		if string(want) != got {
			t.Errorf("%s: %s is stale. Regenerate it, then run `npm test`:\n\n    %s", name, path, playerCardFixtureRegen)
		}
	}
}

// A demo page item (kind page: a torrent its page opened) says the page it
// came from, by host, under the title; any other page says nothing of it.
func TestDemoPageLine(t *testing.T) {
	tpl := resourceTemplates(t)
	line := regexp.MustCompile(`<p class="mb-2 text-sm text-w-muted" data-demo-page>([^<]*)</p>`)
	gd := intentPage("", false)
	if m := line.FindStringSubmatch(execute(t, tpl, "main", pageContext("ru", gd))); m != nil {
		t.Errorf("not a demo: %q", m[1])
	}
	gd.Demo = &sv.DemoExample{Kind: "page", URL: "https://www.pages.example.org/details/item", Hash: intentHash}
	for lang, want := range map[string]string{"ru": "Со страницы pages.example.org", "en": "From a page on pages.example.org"} {
		if m := line.FindStringSubmatch(execute(t, tpl, "main", pageContext(lang, gd))); m == nil || m[1] != want {
			t.Errorf("%s: %v, want %q", lang, m, want)
		}
	}
	gd.Demo = &sv.DemoExample{Kind: "torrent", URL: "magnet:?xt=urn:btih:" + intentHash}
	if m := line.FindStringSubmatch(execute(t, tpl, "main", pageContext("ru", gd))); m != nil {
		t.Errorf("a torrent item: %q", m[1])
	}
}

// The report button of a post's video is the short "report a problem": it
// is not "this file" to its viewer, and the long ru label took two lines on
// a phone. A direct link keeps "with this file".
func TestClipReportLabel(t *testing.T) {
	tpl := resourceTemplates(t)
	report := regexp.MustCompile(`(?s)data-umami-event="report-problem">\s*(?:\{\{[^}]*\}\})?\s*([^<]*?)\s*</a>`)
	for _, c := range []struct {
		kind, want string
	}{{api.LinkKindClip, "Сообщить о проблеме"}, {"direct", "Сообщить о проблеме с этим файлом"}} {
		m := report.FindStringSubmatch(execute(t, tpl, "main", pageContext("ru", clipPage(c.kind, "a.mp4", ""))))
		if m == nil || m[1] != c.want {
			t.Errorf("%s: %v, want %q", c.kind, m, c.want)
		}
	}
}

// Each file of the list wears its kind's icon (2026-12 audit: 23 rows with
// one icon, 0 B files included): rest-api's media format, the extension for
// what it leaves unknown, a document for the rest.
func TestFileKind(t *testing.T) {
	h := NewHelper("test-secret")
	for _, c := range []struct {
		item ra.ListItem
		want string
	}{
		{ra.ListItem{MediaFormat: ra.Video, Ext: "mkv"}, "video"},
		{ra.ListItem{MediaFormat: ra.Audio, Ext: "flac"}, "audio"},
		{ra.ListItem{MediaFormat: ra.Subtitle, Ext: "srt"}, "subtitle"},
		{ra.ListItem{MediaFormat: ra.Image, Ext: "jpg"}, "image"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "WMV"}, "video"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "idx"}, "subtitle"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "rar"}, "archive"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: ".zip"}, "archive"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "txt"}, "other"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "ac3"}, "audio"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "DTSHD"}, "audio"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "thd"}, "audio"},
		{ra.ListItem{MediaFormat: ra.Unknown, Ext: "ec3"}, "audio"},
		{ra.ListItem{}, "other"},
	} {
		if got := h.FileKind(c.item); got != c.want {
			t.Errorf("%+v: %q, want %q", c.item, got, c.want)
		}
	}
	// In the list: each row the icon of its kind, drawn (2026-12 audit: 23
	// rows with one icon).
	tpl := resourceTemplates(t)
	gd := intentPage("", true)
	files := map[string]ra.ListItem{
		"video": {MediaFormat: ra.Video, Ext: "mkv"}, "audio": {MediaFormat: ra.Unknown, Ext: "dts"},
		"subtitle": {MediaFormat: ra.Subtitle, Ext: "srt"}, "image": {MediaFormat: ra.Image, Ext: "png"},
		"archive": {MediaFormat: ra.Unknown, Ext: "rar"}, "other": {MediaFormat: ra.Unknown, Ext: "nfo"},
	}
	gd.List.Items = nil
	for k, it := range files {
		it.ID, it.Name, it.PathStr, it.Type = "item-"+k, k+"."+it.Ext, "/dir/"+k+"."+it.Ext, ra.ListTypeFile
		gd.List.Items = append(gd.List.Items, it)
	}
	gd.Item = &gd.List.Items[0]
	rows := regexp.MustCompile(`(?s)<span class="size-5 shrink-0 [^"]*" data-file-kind="([a-z]+)">(.*?)</span>`).FindAllStringSubmatch(execute(t, tpl, "list", pageContext("ru", gd)), -1)
	seen := map[string]bool{}
	for _, m := range rows {
		seen[m[1]] = true
		if !strings.Contains(m[2], kindIcons[m[1]]) {
			t.Errorf("the %s row draws another icon:\n%s", m[1], m[2])
		}
	}
	if len(seen) != len(files) {
		t.Errorf("rows %v, want one of each of %d kinds", seen, len(files))
	}
}

// kindIcons: a piece of each kind's own path in partials/icons.html
// kind_icon (heroicons outline; the torrent's is the magnet button's).
var kindIcons = map[string]string{
	"video": "M3.375 19.5h17.25",
	"audio": "m9 9 10.5-3", "subtitle": "M7.5 8.25h9m-9 3H12", "image": "m2.25 15.75 5.159-5.159",
	"archive": "m20.25 7.5-.625 10.632", "link": "M13.19 8.688", "post": "m15.75 10.5 4.72-4.72",
	"upload": "M3 16.5v2.25A2.25 2.25 0 0 0 5.25 21h13.5A2.25 2.25 0 0 0 21 18.75V16.5m-13.5-9L12 3",
	"other":  "M19.5 14.25v-2.625", "torrent": "m6 15-4-4 6.75-6.77",
}

// kind_icon draws each kind's own icon, and no other kind's: one template
// for the file list and the library rows.
func TestKindIcon(t *testing.T) {
	tpl := resourceTemplates(t)
	for kind, path := range kindIcons {
		out := execute(t, tpl, "kind_icon", kind)
		if !strings.Contains(out, path) {
			t.Errorf("%s: no %q in\n%s", kind, path, out)
		}
		for other, p := range kindIcons {
			if p != path && strings.Contains(out, p) {
				t.Errorf("%s draws %s's icon too", kind, other)
			}
		}
	}
}
