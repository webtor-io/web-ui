package template_test

import (
	"bytes"
	"html/template"
	"strings"
	"testing"

	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/handlers/action"
	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/stremio"
	"github.com/webtor-io/web-ui/services/uploads"
)

const (
	embedMagnet = "magnet:?xt=urn:btih:13579bdf02468ace13579bdf02468ace13579bdf"
	upload0     = "9c5db5752b7c0123456789abcdef0123456789ab" // an account's own upload
	torrentT    = "0123456789abcdef0123456789abcdef01234567"
)

// The player offers an embed code only where the instance serves embeds:
// the page renders #embed then, and Player.jsx shows the Embed button only
// when #embed exists. The code names this instance -- without baseUrl the
// SDK points at webtor.io, which does not serve embeds. A resource without a
// magnet (an upload) has no embed code: the SDK plays a magnet.
func TestStreamVideoEmbedDialogFollowsTheInstance(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		out := renderStreamVideoForEmbed(t, enabled, embedMagnet, "res")
		has := strings.Contains(out, `<dialog class="modal" id="embed">`)
		if has != enabled {
			t.Fatalf("embedEnabled=%v: #embed rendered=%v", enabled, has)
		}
		if enabled && !strings.Contains(out, `data-config='{"baseUrl":"https://tv.example.lan"}'`) {
			t.Errorf("the embed code does not name this instance:\n%s", elementBetween(out, `id="embed"`, `</dialog>`))
		}
	}
	if out := renderStreamVideoForEmbed(t, true, "", upload0); strings.Contains(out, `<dialog class="modal" id="embed">`) {
		t.Error("no magnet: #embed rendered")
	}
}

// Share sends the link of the resource page; an upload's page opens for its
// owner alone, so its player has no link to share.
func TestStreamVideoShareURL(t *testing.T) {
	if out := renderStreamVideoForEmbed(t, true, "", upload0); strings.Contains(out, "data-share-url") {
		t.Error("an upload: data-share-url rendered")
	}
	if out := renderStreamVideoForEmbed(t, true, embedMagnet, torrentT); !strings.Contains(out, `data-share-url="https://tv.example.lan/`+torrentT+`?file=movie.mkv"`) {
		t.Errorf("a torrent: no data-share-url:\n%s", elementBetween(out, "<video", ">"))
	}
}

func elementBetween(s, from, to string) string {
	i := strings.Index(s, from)
	if i < 0 {
		return ""
	}
	j := strings.Index(s[i:], to)
	if j < 0 {
		return s[i:]
	}
	return s[i : i+j]
}

func renderStreamVideoForEmbed(t *testing.T, enabled bool, magnet, id string) string {
	t.Helper()
	helper := action.NewHelper()
	echo := func(lang, key string) string { return key }
	echoVariadic := func(lang, key string, args ...interface{}) string { return key }
	echoHTML := func(lang, key string, args ...interface{}) template.HTML { return template.HTML(key) }
	funcs := template.FuncMap{
		"getSubtitles":       helper.GetSubtitles,
		"getAudioTracks":     helper.GetAudioTracks,
		"hasControls":        helper.HasControls,
		"getDurationSec":     helper.GetDurationSec,
		"userSubtitleView":   helper.UserSubtitleView,
		"subtitleLangGroups": helper.SubtitleLangGroups,
		"stremioLanguages":   func() []stremio.Language { return stremio.Languages },
		"originCode":         helper.OriginCode,
		"originCodeForBadge": helper.OriginCodeForBadge,
		"originKey":          helper.OriginKey,
		"originHintKey":      helper.OriginHintKey,
		"propertyTags":       helper.PropertyTags,
		"audioSuffix":        helper.AudioSuffix,
		"langDisplay":        stremio.NewHelper().LangDisplay,
		"langDisplayIn":      stremio.NewHelper().LangDisplayIn,
		"domain":             func() string { return "https://tv.example.lan" },
		"embedEnabled":       func() bool { return enabled },
		"langPath":           func(lang, p string) string { return p },
		"json":               func(v interface{}) template.JS { return template.JS("{}") },
		"asset":              func(p string) template.HTML { return template.HTML(p) },
		"hasAuth":            func(interface{}) bool { return false },
		"promoOffer":         func() *offer.Offer { return nil },
		"trialURL":           offer.TrialURL,
		"tn":                 func(lang, key string, n int, args ...any) string { return key },
		"withContext":        func(ctx, data interface{}) interface{} { return map[string]interface{}{"Ctx": ctx, "Data": data} },
		"t":                  echo,
		"tp":                 echoVariadic,
		"tpHTML":             echoHTML,
		"uploadOwned":        uploads.Owned,
	}
	tpl, err := template.New("stream_video.html").Funcs(funcs).
		ParseFiles("../../templates/views/action/stream_video.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tpl.Parse(`{{ define "user_subtitles_view" }}<!--stub-->{{ end }}{{ define "grace/offer" }}{{ end }}`); err != nil {
		t.Fatal(err)
	}
	data := &scripts.StreamContent{
		ExportTag:           &ra.ExportTag{},
		Resource:            &ra.ResourceResponse{MagnetURI: magnet},
		Item:                &ra.ListItem{PathStr: "movie.mkv"},
		EIURL:               "http://ei.example.com",
		VideoStreamUserData: &models.VideoStreamUserData{ResourceID: id, ItemID: "item"},
		Settings:            &models.StreamSettings{},
		ExternalData:        &models.ExternalData{},
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "main", map[string]interface{}{"Data": data, "Lang": "en"}); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}
