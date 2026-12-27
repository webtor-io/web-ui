package enrich

import (
	"context"
	"encoding/json"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/urfave/cli"
	ra "github.com/webtor-io/rest-api/services"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
)

// anyTitleMapper matches every title it is asked about, so a row that
// reaches a search is linked; searched records the titles.
type anyTitleMapper struct{ searched []string }

func (m *anyTitleMapper) GetName() string { return "TMDB" }
func (m *anyTitleMapper) Map(_ context.Context, vc *models.VideoContent, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	m.searched = append(m.searched, vc.Title)
	return &models.VideoMetadata{VideoID: "tt9" + vc.Title, Title: vc.Title}, nil
}
func (m *anyTitleMapper) MapByID(_ context.Context, id string, _ models.ContentType, _ bool) (*models.VideoMetadata, error) {
	return &models.VideoMetadata{VideoID: id, Title: "Quiet Harbor Days"}, nil
}

func TestUntitledName(t *testing.T) {
	for _, tc := range []struct {
		path string
		root bool
		want string
	}{
		{"/1080p.mkv", false, "1080p"},
		{"/Videos/2019-03-01.mp4", false, "2019-03-01"},
		{"/WEB-DL 1080p.HDR.mkv", false, "WEB-DL 1080p.HDR"},
		{"/.mkv", false, ".mkv"},
		{"/S01E01.mkv", true, "S01E01"},
		{"/Season.1/E01.mkv", true, "Season.1"},
		{"/1080p/Disc 1/E01.mkv", true, "1080p"},
	} {
		if got := untitledName(tc.path, tc.root); got != tc.want {
			t.Errorf("untitledName(%q, %v) = %q, want %q", tc.path, tc.root, got, tc.want)
		}
	}
}

// A path that parses to no title at all used to fail the whole resource:
// go-pg writes an empty string as NULL into the NOT NULL title column, and
// the Error row is never enriched again without --force-error.
func TestEnrichUntitledRow(t *testing.T) {
	cases := []struct {
		name   string
		id     string
		paths  []string
		series bool
		title  string
		hint   string // a hint video id links the row all the same
	}{
		{"single file", "0e1a0e1a0e1a0e1a0e1a0e1a0e1a0e1a0e1a0e1a", []string{"/1080p.mkv"}, false, "1080p", ""},
		{"dated file", "0e1b0e1b0e1b0e1b0e1b0e1b0e1b0e1b0e1b0e1b", []string{"/2019-03-01.mp4"}, false, "2019-03-01", ""},
		{"under a container folder", "0e1c0e1c0e1c0e1c0e1c0e1c0e1c0e1c0e1c0e1c",
			[]string{"/Videos/1080p.mp4", "/Videos/2160p.mp4"}, false, "1080p", ""},
		{"single-file episode", "0e1d0e1d0e1d0e1d0e1d0e1d0e1d0e1d0e1d0e1d", []string{"/S01E01.mkv"}, true, "S01E01", ""},
		{"season folder", "0e1e0e1e0e1e0e1e0e1e0e1e0e1e0e1e0e1e0e1e",
			[]string{"/Season.1/E01.mkv", "/Season.1/E02.mkv", "/Season.1/E03.mkv"}, true, "Season.1", ""},
		{"compilation", "0e1f0e1f0e1f0e1f0e1f0e1f0e1f0e1f0e1f0e1f",
			[]string{"/1080p/2160p.mkv", "/1080p/720p.mkv", "/1080p/480p.mkv"}, true, "1080p", ""},
		{"hint", "0e200e200e200e200e200e200e200e200e200e20", []string{"/HDRip.avi"}, false, "HDRip", "tt9000401"},
		// Stand-ins short enough to be low-signal queries: judged by them,
		// cleanup-matches would detach the hint link.
		{"hint, short stand-in", "0e210e210e210e210e210e210e210e210e210e21", []string{"/E01.mkv"}, false, "E01", "tt9000402"},
		{"hint, short series root", "0e220e220e220e220e220e220e220e220e220e22",
			[]string{"/S01/E01.mkv", "/S01/E02.mkv", "/S01/E03.mkv"}, true, "S01", "tt9000403"},
		{"hint, series under a container folder", "0e240e240e240e240e240e240e240e240e240e24",
			[]string{"/Videos/S01E01.mkv", "/Videos/S01E02.mkv", "/Videos/S01E03.mkv"}, true, "Videos", "tt9000405"},
		// Control: a titled row is still judged by its title.
		{"titled, hint", "0e230e230e230e230e230e230e230e230e230e23", []string{"/Saltmarrow.2019.mkv"}, false, "Saltmarrow", "tt9000404"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, tc := range cases {
			if r.URL.Path != "/resource/"+tc.id+"/list" {
				continue
			}
			resp := ra.ListResponse{Count: len(tc.paths)}
			for i, p := range tc.paths {
				resp.Items = append(resp.Items, ra.ListItem{Type: ra.ListTypeFile, Index: i, PathStr: p,
					MediaFormat: ra.Video, Size: 1 << 30})
			}
			b, _ := json.Marshal(resp)
			_, _ = w.Write(b)
			return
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
	mapper := &anyTitleMapper{}
	db := pgtest.Start(t)
	e := &Enricher{pg: pgtest.CS(t, db), api: api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client()),
		mappers: []MetadataMapper{mapper}}
	ctx := context.Background()
	for _, tc := range cases {
		mapper.searched = nil
		if err := e.Enrich(ctx, tc.id, false, tc.hint); err != nil {
			t.Fatal(err)
		}
		var mi models.MediaInfo
		if err := db.Model(&mi).Where("resource_id = ?", tc.id).Select(); err != nil {
			t.Fatal(err)
		}
		if mi.Error != nil {
			t.Errorf("%s: %s", tc.name, *mi.Error)
			continue
		}
		if mi.Status != int16(models.MediaInfoStatusDone) {
			t.Errorf("%s: status %d", tc.name, mi.Status)
		}
		var titles []string
		linked := false
		if tc.series {
			ss, err := models.GetSeriesByResourceID(ctx, db, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range ss {
				titles = append(titles, s.Title)
				linked = linked || s.SeriesMetadataID != nil
			}
		} else {
			mv, err := models.GetMoviesByResourceID(ctx, db, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range mv {
				titles = append(titles, m.Title)
				linked = linked || m.MovieMetadataID != nil
			}
		}
		if len(titles) != 1 || titles[0] != tc.title {
			t.Errorf("%s: titles %q, want [%q]", tc.name, titles, tc.title)
		}
		// The stand-in title names the row for people, it is no search key.
		if linked != (tc.hint != "") || len(mapper.searched) > 0 {
			t.Errorf("%s: searched %q, linked %v", tc.name, mapper.searched, linked)
		}
	}
	// cleanup-matches judges what these list: every titled link, no
	// untitled one.
	mm, err := models.ListMovieMetadataMatches(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	sm, err := models.ListSeriesMetadataMatches(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, r := range append(mm, sm...) {
		listed = append(listed, r.QueryTitle)
	}
	if len(listed) != 1 || listed[0] != "Saltmarrow" {
		t.Errorf("cleanup-matches lists %q, want [\"Saltmarrow\"]", listed)
	}
}
