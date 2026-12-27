package enrich

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/tmdb"
)

// TMDB lists a movie's titles under "titles" and a series' under "results".
func TestTMDBOtherTitles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := map[string]string{
			"/3/movie/7/alternative_titles": `{"titles":[{"iso_3166_1":"FR","title":"Still Boat"},{"title":""},{"title":"Still Boat"},{"title":"Тихий паром"}]}`,
			"/3/tv/7/alternative_titles":    `{"results":[{"title":"Marsh Tide"}]}`,
		}[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	for _, f := range tmdb.RegisterFlags(nil) {
		f.Apply(fs)
	}
	if err := fs.Parse([]string{"--tmdb-api-key=k", "--tmdb-api-secure=false", "--tmdb-api-host=" + u.Hostname(), "--tmdb-api-port=" + u.Port()}); err != nil {
		t.Fatal(err)
	}
	s := &TMDB{api: tmdb.New(cli.NewContext(nil, fs, nil), srv.Client())}
	for _, c := range []struct {
		id   string
		ct   models.ContentType
		want []string
	}{
		{"tmdb7", models.ContentTypeMovie, []string{"Still Boat", "Тихий паром"}},
		{"tmdb7", models.ContentTypeSeries, []string{"Marsh Tide"}},
		{"tmdb8", models.ContentTypeMovie, nil},
	} {
		if got, err := s.OtherTitles(context.Background(), c.id, c.ct); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %s: %q, %v; want %q", c.id, c.ct, got, err, c.want)
		}
	}
}
