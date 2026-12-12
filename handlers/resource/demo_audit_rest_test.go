package resource

import (
	"html/template"
	"regexp"
	"strings"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/services/api"
	sv "github.com/webtor-io/web-ui/services/common"
)

// The 2026-12 demo audit, the rest: what the resource page draws for it.

// A video's card carries the slow-start box (app/action.js shows it at the
// player's verdict): "taking long", the file's download with its size, Watch
// again and the report form -- buttons that submit the card's own forms, so
// each one's form must be there by its id. Not for an image: no player.
func TestSlowStartBox(t *testing.T) {
	tpl := resourceTemplates(t)
	for _, c := range []struct {
		format ra.MediaFormat
		want   bool
	}{{ra.Video, true}, {ra.Audio, true}, {ra.Image, false}} {
		gd := intentPage("", false)
		gd.Item.MediaFormat = c.format
		out := execute(t, tpl, "file", pageContext("ru", gd))
		box := between(out, `data-slow-start`, `</div>
    </div>`)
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
			`data-failed-text="Не удалось начать воспроизведение в браузере"`,
			`data-slow-title="slow">Воспроизведение долго не начинается</p>`,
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
		// The log's next sibling: app/action.js finds it there.
		if !regexp.MustCompile(`<div id="log-item-mp4"[^>]*></div>\s*<div class="hidden[^"]*" data-slow-start`).MatchString(out) {
			t.Errorf("%q: the box is not right after the card's log", c.format)
		}
	}
}

// A demo item's clip ends on its card (lib/demoEnd.js): the visitor's own
// link on the home page, and a guest's sign-in. Nothing on any other page.
func TestDemoEndCard(t *testing.T) {
	tpl := resourceTemplates(t)
	gd := intentPage("", false)
	if out := execute(t, tpl, "file", pageContext("ru", gd)); strings.Contains(out, "data-demo-end") {
		t.Error("a page that is no demo has the card")
	}
	gd.Demo = &sv.DemoExample{Kind: "file", ID: intentHash}
	guest := pageContext("ru", gd)
	guest.Path = "/" + intentHash
	out := between(execute(t, tpl, "file", guest), "data-demo-end", "</div></div>")
	for _, want := range []string{`href="/ru/"`, `>Попробуйте свою ссылку</a>`, `href="/ru/login?return-url=%2fru%2f` + intentHash + `"`, `>Войти</a>`} {
		if !strings.Contains(out, want) {
			t.Errorf("guest: no %q in\n%s", want, out)
		}
	}
	user := pageContext("ru", gd)
	user.User = signedIn
	out = between(execute(t, tpl, "file", user), "data-demo-end", "</div></div>")
	if !strings.Contains(out, "Попробуйте свою ссылку") || strings.Contains(out, "/login") {
		t.Errorf("signed in: the own link and no sign-in, got\n%s", out)
	}
}

// The chip over the header says what the resource is with an icon of its
// own -- never the download arrow, which made it read as a button. A post's
// video names its platform by the link's host, the label from the platform
// list (platformLabel); a host the list does not name leaves "Post".
func TestTypeChip(t *testing.T) {
	funcs := intentFuncs(t)
	funcs["platformLabel"] = func(host string) string {
		if host == "video.example.org" {
			return "Example"
		}
		return ""
	}
	tpl, err := template.New("get.html").Funcs(funcs).ParseFiles(
		"../../templates/views/resource/get.html",
		"../../templates/partials/resource/tool_intent.html",
		"../../templates/partials/file.html",
		"../../templates/partials/list.html",
		"../../templates/partials/button.html",
		"../../templates/partials/stream_button.html",
		"../../templates/partials/icons.html",
		"../../templates/partials/upload/log.html",
		"../../templates/partials/job_log.html",
	)
	if err != nil {
		t.Fatal(err)
	}
	stubTemplates(t, tpl, "resource/status", "promo", "vault/button", "library/button",
		"user_video_status/movie_button", "user_video_status/series_button", "user_video_status/rate_button",
		"resource/release_subscribe_banner", "get_ads", "vault/pledge-modal", "user_video_status/rate-modal", "get_extra")
	chip := regexp.MustCompile(`(?s)<div class="hidden sm:inline-flex badge[^"]*" data-resource-kind="([a-z]+)">\s*<span class="w-3.5 h-3.5 shrink-0">(.*?)</span>\s*(.*?)\s*</div>`)
	post := func(host string) *GetData {
		gd := clipPage(api.LinkKindClip, "A post.mp4", "")
		gd.Resource.Link.Host = host
		return gd
	}
	for _, c := range []struct {
		name        string
		gd          *GetData
		kind, label string
	}{
		{"torrent", intentPage("", false), "torrent", "Торрент"},
		{"movie", func() *GetData { gd := intentPage("", false); gd.Movie = creditsMovie("tt1"); return gd }(), "movie", "Фильм"},
		{"link", clipPage("direct", "a.mp4", ""), "link", "Ссылка"},
		{"post", post("video.example.org"), "post", "Пост · Example"},
		{"post, a subdomain is the list's to match", post("unknown.example.net"), "post", "Пост"},
	} {
		m := chip.FindStringSubmatch(execute(t, tpl, "main", pageContext("ru", c.gd)))
		if m == nil {
			t.Errorf("%s: no chip", c.name)
			continue
		}
		if m[1] != c.kind || m[3] != c.label {
			t.Errorf("%s: %s %q, want %s %q", c.name, m[1], m[3], c.kind, c.label)
		}
		if strings.Contains(m[2], "M16.5 12L12 16.5") || strings.Contains(m[2], "16.5 12 12 16.5") {
			t.Errorf("%s: the chip wears the download arrow", c.name)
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
		{ra.ListItem{}, "other"},
	} {
		if got := h.FileKind(c.item); got != c.want {
			t.Errorf("%+v: %q, want %q", c.item, got, c.want)
		}
	}
	// In the list: one icon per kind, by the helper's word.
	tpl := resourceTemplates(t)
	gd := intentPage("", true)
	gd.List.Items[1].MediaFormat = ra.Subtitle
	out := execute(t, tpl, "list", pageContext("ru", gd))
	for _, k := range []string{"video", "subtitle"} {
		if !strings.Contains(out, `data-file-kind="`+k+`"`) {
			t.Errorf("no %s row icon in the list", k)
		}
	}
}
