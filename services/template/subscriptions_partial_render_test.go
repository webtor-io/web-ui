package template

import (
	"bytes"
	"html/template"
	"os"
	"strings"
	"testing"
	"time"

	uuid "github.com/satori/go.uuid"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/stremio"
)

// TestSubscriptionsPartialRenders parses and executes the profile
// subscriptions section standalone, for the reason spelled out in
// TestTorznabIndexersPartialRenders: a bad partial takes the process down at
// startup, and a nil deref inside a range only surfaces at execute time.
//
// The rows below are the four shapes the table actually produces: a season
// waiting for its first poll, an active season, a movie with no poster and
// no title (metadata lookup failed on subscribe), and a finished one.
func TestSubscriptionsPartialRenders(t *testing.T) {
	// Real translation helpers for the same reason as the banner test: a
	// key-echoing stub cannot tell `t` from `tp`, and the difference is
	// what puts "<no value>" on the page.
	locales, err := os.OpenRoot("../../locales")
	if err != nil {
		t.Fatalf("locales: %v", err)
	}
	defer locales.Close()
	helper := i18n.NewHelper(i18n.New(locales.FS()))
	stremioHelper := stremio.NewHelper()

	funcs := template.FuncMap{
		"t":           helper.T,
		"tp":          helper.Tp,
		"langPath":    func(lang, p string) string { return p },
		"asset":       func(p string) template.HTML { return template.HTML("<script src=\"" + p + "\"></script>") },
		"isPaid":      func(_ interface{}) bool { return false },
		"withContext": func(ctx, data interface{}) interface{} { return data },
		"timeAgoLang": func(lang string, tm time.Time) string { return "1 hour ago" },
		// The real vocabulary and language list, so the per-row preference
		// editor is exercised with what it actually renders.
		"stremioResolutions":  stremioHelper.StremioResolutions,
		"stremioLanguages":    stremioHelper.StremioLanguages,
		"stremioLanguageName": stremioHelper.StremioLanguageName,
	}
	tpl, err := template.New("subscriptions.html").Funcs(funcs).
		ParseFiles("../../templates/partials/profile/subscriptions.html")
	if err != nil {
		t.Fatalf("failed to parse partial: %v", err)
	}

	season := int16(3)
	title := "The Kettles"
	poster := "https://example.com/poster.jpg"
	checked := time.Now().Add(-time.Hour)

	for _, tt := range []struct {
		name string
		data []models.ReleaseSubscription
	}{
		{name: "empty list"},
		{
			name: "season awaiting first poll",
			data: []models.ReleaseSubscription{{
				ID:      uuid.NewV4(),
				Kind:    models.ReleaseSubscriptionKindSeason,
				VideoID: "tt9000001",
				Season:  &season,
				Title:   &title,
				State:   models.ReleaseSubscriptionStatePendingBaseline,
				Enabled: true,
			}},
		},
		{
			name: "active season with poster and a poll behind it",
			data: []models.ReleaseSubscription{{
				ID:            uuid.NewV4(),
				Kind:          models.ReleaseSubscriptionKindSeason,
				VideoID:       "tt9000001",
				Season:        &season,
				Title:         &title,
				PosterURL:     &poster,
				State:         models.ReleaseSubscriptionStateActive,
				Enabled:       true,
				LastCheckedAt: &checked,
			}},
		},
		{
			// Nothing but the id: the metadata lookup failed when this row
			// was written, so title and poster are both nil.
			name: "movie without metadata",
			data: []models.ReleaseSubscription{{
				ID:      uuid.NewV4(),
				Kind:    models.ReleaseSubscriptionKindMovie,
				VideoID: "tt9000002",
				State:   models.ReleaseSubscriptionStateActive,
				Enabled: false,
			}},
		},
		{
			name: "completed season",
			data: []models.ReleaseSubscription{{
				ID:      uuid.NewV4(),
				Kind:    models.ReleaseSubscriptionKindSeason,
				VideoID: "tt9000001",
				Season:  &season,
				Title:   &title,
				State:   models.ReleaseSubscriptionStateCompleted,
				Enabled: true,
			}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := map[string]interface{}{
				"Lang":   "en",
				"Claims": nil,
				"Data": map[string]interface{}{
					"Subscriptions":     tt.data,
					"SubscriptionLimit": 3,
				},
			}
			var buf bytes.Buffer
			if err := tpl.ExecuteTemplate(&buf, "profile/subscriptions", ctx); err != nil {
				t.Fatalf("failed to render partial: %v", err)
			}
			out := buf.String()
			if !strings.Contains(out, "Release subscriptions") {
				t.Errorf("rendered output is missing the section heading:\n%s", out)
			}
			if strings.Contains(out, "<no value>") {
				t.Errorf("a template parameter did not arrive:\n%s", out)
			}
			if strings.Contains(out, "profile.subscriptions.") {
				t.Errorf("an untranslated message key reached the page:\n%s", out)
			}
			// The per-row preference editor renders for every row: the
			// resolution vocabulary and the language dropdown.
			if len(tt.data) > 0 {
				// The poster goes through our endpoint, not the upstream URL
				// the metadata snapshot carries.
				if !strings.Contains(out, "/lib/series/poster/tt9000001/160.jpg") && !strings.Contains(out, "/lib/movie/poster/") {
					t.Errorf("poster is not served through our endpoint:\n%s", out)
				}
				if strings.Contains(out, "https://img/poster.jpg") {
					t.Errorf("the upstream poster URL reached the page:\n%s", out)
				}
				if strings.Count(out, "modal-action") != 1 {
					t.Errorf("want exactly one modal-action per dialog, got %d:\n%s", strings.Count(out, "modal-action"), out)
				}
				// The editor is a dialog behind a gear, built like every
				// other modal in the product: modal-box, its own form
				// posting to its own endpoint, method="dialog" to close.
				for _, want := range []string{
					"prefs-subscription", "<dialog", "modal-box",
					"/subscription/preferences/", `name="res" value="1080p"`, `name="lang"`,
					`method="dialog"`, "Quality and language",
					// One modal-action holds both buttons, so the submit is
					// tied to the form by id rather than nested in it.
					`form="subscription-prefs-form-`,
				} {
					if !strings.Contains(out, want) {
						t.Errorf("preference dialog is missing %q:\n%s", want, out)
					}
				}
			}
		})
	}
}
