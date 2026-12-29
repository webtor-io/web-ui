package enrich

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	uuid "github.com/satori/go.uuid"
	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

type countingMapper struct{ calls int }

func (m *countingMapper) GetName() string { return "counting" }

func (m *countingMapper) Map(context.Context, *models.VideoContent, models.ContentType, bool) (*models.VideoMetadata, error) {
	m.calls++
	return nil, nil
}

// A clip is a post's video: its name is the post's title, never a film's.
// Enrichment classifies it (the adult blur) and stops there — no title search,
// no AI, and the film an earlier run matched to it goes. A direct link to a
// file is a file like any other.
func TestEnrichClipSkipsMappers(t *testing.T) {
	const (
		clipID   = "a71016d62482c11b0000000000000000000000c1"
		directID = "a71016d62482d12e0000000000000000000000d1"
		brokenID = "a71016d62482e00e0000000000000000000000e1"
	)
	// brokenID lists like the others; only the resource itself fails.
	kinds := map[string]string{clipID: api.LinkKindClip, directID: "direct", brokenID: ""}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for id, kind := range kinds {
			switch r.URL.Path {
			case "/resource/" + id:
				if kind == "" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = w.Write([]byte(`{"id":"` + id + `","name":"Evening walk by the river WEB-DL.mp4","files_count":1,` +
					`"link":{"kind":"` + kind + `","host":"posts.example.org"}}`))
				return
			case "/resource/" + id + "/list":
				b, _ := json.Marshal(ra.ListResponse{Count: 1, Items: []ra.ListItem{{Type: ra.ListTypeFile,
					Name: "Evening walk by the river WEB-DL.mp4", PathStr: "/Evening walk by the river WEB-DL.mp4",
					MediaFormat: ra.Video, Size: 52428800}}})
				_, _ = w.Write(b)
				return
			}
		}
		t.Errorf("unexpected %v %v", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range api.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
		"--webtor-secret=test", "--rapidapi-host="}); err != nil {
		t.Fatal(err)
	}
	db := pgtest.Start(t)
	m := &countingMapper{}
	e := &Enricher{pg: pgtest.CS(t, db), api: api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client()), mappers: []MetadataMapper{m}}
	ctx := context.Background()
	status := func(id string) models.MediaInfoStatus {
		t.Helper()
		var mi models.MediaInfo
		if err := db.Model(&mi).Where("resource_id = ?", id).Select(); err != nil {
			t.Fatalf("media_info of %v: %v", id, err)
		}
		return models.MediaInfoStatus(mi.Status)
	}

	t.Run("clip", func(t *testing.T) {
		// What an earlier run left: a film and a series matched to the clip.
		if _, err := models.TryInsertOrLockMediaInfo(ctx, db, clipID, 0, false); err != nil {
			t.Fatal(err)
		}
		if err := models.ReplaceMoviesForResource(ctx, db, clipID, []*models.Movie{{VideoContent: &models.VideoContent{ResourceID: clipID, Title: "A film"}}}); err != nil {
			t.Fatal(err)
		}
		sid := uuid.NewV4()
		show := &models.Series{SeriesID: sid, VideoContent: &models.VideoContent{ResourceID: clipID, Title: "A show"},
			Episodes: []*models.Episode{{SeriesID: sid, ResourceID: clipID}}}
		if err := models.ReplaceSeriesForResource(ctx, db, clipID, []*models.Series{show}); err != nil {
			t.Fatal(err)
		}
		m.calls = 0
		if err := e.Enrich(ctx, clipID, true, ""); err != nil {
			t.Fatal(err)
		}
		if m.calls != 0 {
			t.Errorf("a clip went to the mappers %d times", m.calls)
		}
		if got := status(clipID); got != models.MediaInfoStatusNoMedia {
			t.Errorf("status %v, want NoMedia", got)
		}
		if rm, err := models.GetResourceMetadataByResourceID(ctx, db, clipID); err != nil || rm == nil {
			t.Errorf("a clip is still classified: %+v, %v", rm, err)
		}
		if mv, err := models.GetMoviesByResourceID(ctx, db, clipID); err != nil || len(mv) != 0 {
			t.Errorf("the film matched earlier stays: %d, %v", len(mv), err)
		}
		if sr, err := models.GetSeriesByResourceID(ctx, db, clipID); err != nil || len(sr) != 0 {
			t.Errorf("the series matched earlier stays: %d, %v", len(sr), err)
		}
	})

	t.Run("direct", func(t *testing.T) {
		m.calls = 0
		if err := e.Enrich(ctx, directID, false, ""); err != nil {
			t.Fatal(err)
		}
		if m.calls == 0 {
			t.Error("a direct link was not searched")
		}
		if got := status(directID); got != models.MediaInfoStatusDone {
			t.Errorf("status %v, want Done", got)
		}
		if mv, err := models.GetMoviesByResourceID(ctx, db, directID); err != nil || len(mv) != 1 {
			t.Errorf("movies of a direct link: %d, %v", len(mv), err)
		}
	})

	t.Run("lookup fails", func(t *testing.T) {
		m.calls = 0
		if err := e.Enrich(ctx, brokenID, false, ""); err != nil {
			t.Fatal(err)
		}
		if got := status(brokenID); got != models.MediaInfoStatusError {
			t.Errorf("status %v, want Error", got)
		}
		if m.calls != 0 {
			t.Errorf("searched %d times without knowing the kind", m.calls)
		}
		// An Error row is not enriched again without force: classified now
		// or never blurred.
		if rm, err := models.GetResourceMetadataByResourceID(ctx, db, brokenID); err != nil || rm == nil {
			t.Errorf("a link of unknown kind is not classified: %+v, %v", rm, err)
		}
	})
}
