package sitemap

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/webtor-io/web-ui/handlers/common"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/platforms"
)

// The sitemap lists pages meant to rank. The /trial short link (a redirect
// to a checkout) and the Stremio paywall clips under /pub/stremio are not
// such pages; this pins that nobody adds them.
func TestSitemapLeavesOutTheTrialLinkAndThePaywallClips(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &Handler{baseURL: "https://webtor.io"}
	r := gin.New()
	r.GET("/sitemap.xml", h.sitemap)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	body := w.Body.String()
	for _, p := range []string{"/trial", "/pub/", ".mp4"} {
		if strings.Contains(body, p) {
			t.Errorf("sitemap lists %q", p)
		}
	}
	if !strings.Contains(body, "<loc>https://webtor.io/about</loc>") {
		t.Error("sitemap did not render its pages — the check above proves nothing")
	}
}

// A platform page is in the sitemap, with its language versions, while the
// platform list has the platform, and leaves it when the list drops it.
func TestSitemapFollowsThePlatformList(t *testing.T) {
	saved, langs := slices.Clone(common.Tools), i18n.SupportedLangs
	t.Cleanup(func() { common.Tools, i18n.SupportedLangs = saved, langs })
	// i18n.New fills the languages at startup.
	i18n.SupportedLangs = []string{"en", "ru"}
	on := true
	common.AddPlatformPages([]platforms.Site{{Name: "example", Label: "Example", Slug: "example-video-downloader"}},
		func(string) bool { return on }, func(string, string, map[string]any) error { return nil })
	gin.SetMode(gin.TestMode)
	h := &Handler{baseURL: "https://webtor.io"}
	r := gin.New()
	r.GET("/sitemap.xml", h.sitemap)
	for _, state := range []bool{true, false, true} {
		on = state
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/sitemap.xml", nil))
		body := w.Body.String()
		for _, s := range []string{"<loc>https://webtor.io/example-video-downloader</loc>", `hreflang="ru" href="https://webtor.io/ru/example-video-downloader"`} {
			if got := strings.Contains(body, s); got != state {
				t.Errorf("on=%v: %s listed: %v", state, s, got)
			}
		}
		if !strings.Contains(body, "<loc>https://webtor.io/magnet-to-torrent</loc>") {
			t.Errorf("on=%v: the static pages are gone", state)
		}
	}
}
