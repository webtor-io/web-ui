package library

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"flag"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	uuid "github.com/satori/go.uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/poster_resolver"
	"github.com/webtor-io/web-ui/services/thumbnail/thumbtest"
)

// Nothing a private resource's picture depends on -- who asks -- reaches a
// shared cache: the picture, a refusal, a miss and an error all go out with
// "private, no-store" and keep the session cookie. Only the picture of a
// resource rest-api knows and does not call private, and the brand banner,
// are public for a day, on 200 and on 304; such a resource's 404 (nothing to
// show yet) is public for an hour. A 404 is an expected answer: no gin error,
// a debug line; a 500 stays an error.
func TestPosterHeaders(t *testing.T) {
	const (
		hp   = "0123456789abcdef0123456789abcdef01234560" // private
		hq   = "0123456789abcdef0123456789abcdef01234561" // public
		hu   = "0123456789abcdef0123456789abcdef01234562" // unknown to rest-api, matched to a title
		hv   = "0123456789abcdef0123456789abcdef01234563" // unknown to rest-api, nothing about it here
		hn   = "0123456789abcdef0123456789abcdef01234564" // public, nothing about it here
		hpn  = "0123456789abcdef0123456789abcdef01234565" // private, nothing about it here
		hb   = "0123456789abcdef0123456789abcdef01234566" // banned: rest-api refuses it to web-ui too
		hx   = "0123456789abcdef0123456789abcdef01234567" // public, its stored picture does not decode
		hm   = "0123456789abcdef0123456789abcdef01234568" // public, its stored picture cannot be read
		uidA = "76543210fedcba9876543210fedcba9876543210" // holds a record of hp
		uidB = "89abcdef0123456789abcdef0123456789abcdef" // holds none
	)
	t.Chdir("../..") // the banner is read from ./pub
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	s3, store := thumbtest.Start(t)
	ctx := context.Background()

	for i, h := range []string{hp, hq, hu, hb, hx, hm} {
		img := image.NewGray(image.Rect(0, 0, 8, 8))
		for j := range img.Pix {
			img.Pix[j] = uint8(i * 40)
		}
		var body bytes.Buffer
		if err := jpeg.Encode(&body, img, nil); err != nil {
			t.Fatal(err)
		}
		if h == hx {
			body.Truncate(body.Len() / 2)
		}
		sum := sha1.Sum(body.Bytes())
		sha := hex.EncodeToString(sum[:])
		if _, err := db.Model(&models.MediaInfo{ResourceID: h}).Insert(); err != nil {
			t.Fatal(err)
		}
		if err := models.UpsertThumbnail(ctx, db, &models.Thumbnail{ResourceID: h, Path: "/poster.jpg",
			SourceKind: models.ThumbnailSourceImageFile, Hash: sha, Format: "jpg", Size: int64(body.Len())}); err != nil {
			t.Fatal(err)
		}
		if h != hm {
			store.Put("thumbs", sha+".jpg", body.Bytes())
		}
	}

	// The artwork of the title hu is matched to.
	var poster bytes.Buffer
	if err := jpeg.Encode(&poster, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	art := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(poster.Bytes())
	}))
	t.Cleanup(art.Close)
	m := &models.Movie{VideoContent: &models.VideoContent{ResourceID: hu, Title: "Title"}}
	if _, err := db.Model(m).Insert(); err != nil {
		t.Fatal(err)
	}
	mdID, err := models.UpsertMovieMetadata(ctx, db, &models.VideoMetadata{VideoID: "tt0000002", Title: "Title", PosterURL: art.URL + "/p.jpg"})
	if err != nil {
		t.Fatal(err)
	}
	if err := models.LinkMovieToMetadata(ctx, db, m, mdID); err != nil {
		t.Fatal(err)
	}

	// rest-api: web-ui's own reads and the holder get hp; anyone gets hq; hu
	// and hv it does not have; hb it refuses to everyone.
	rest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/resource/")
		var (
			internal bool
			uid      string
		)
		if p, err := jwt.Parse(r.Header.Get("X-Token"), func(*jwt.Token) (any, error) { return []byte("test"), nil }); err == nil {
			mc := p.Claims.(jwt.MapClaims)
			internal = mc["internal"] == true
			uid, _ = mc["uid"].(string)
		}
		switch {
		case id == hb:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"access is forbidden"}`)
		case id == hu || id == hv:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not found"}`)
		case id == hq || id == hn || id == hx || id == hm || internal || uid == uidA:
			_, _ = fmt.Fprintf(w, `{"id":%q,"private":%t}`, id, id == hp || id == hpn)
		case uid == "":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"x","code":"private_torrent","reason":"sign_in"}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":"x","code":"private_torrent","reason":"no_record"}`)
		}
	}))
	t.Cleanup(rest.Close)
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"rest-api down"}`)
	}))
	t.Cleanup(down.Close)

	handler := func(srv *httptest.Server, cl *http.Client) *Handler {
		u, _ := url.Parse(srv.URL)
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		for _, f := range api.RegisterFlags(nil) {
			f.Apply(fs)
		}
		if err := fs.Parse([]string{"--webtor-rest-api-host=" + u.Hostname(), "--webtor-rest-api-port=" + u.Port(),
			"--webtor-secret=test", "--rapidapi-host="}); err != nil {
			t.Fatal(err)
		}
		a := api.New(cli.NewContext(cli.NewApp(), fs, nil), srv.Client())
		th := thumbtest.Service(t, s3, pg, a)
		return &Handler{posterResolver: poster_resolver.New(s3, pg, cl, th, a, "")}
	}
	h := handler(rest, nil)
	withArt := handler(rest, art.Client())
	restDown := handler(down, nil)

	gin.SetMode(gin.TestMode)
	const private, public, public404 = "private, no-store", "public, max-age=86400", "public, max-age=3600"
	log.SetLevel(log.DebugLevel)
	t.Cleanup(func() { log.SetLevel(log.InfoLevel) })
	hook := logtest.NewGlobal()
	etags := map[string]string{}
	for _, c := range []struct {
		name   string
		h      *Handler
		path   string
		claims *api.Claims
		signed bool   // a signed-in user
		etagOf string // If-None-Match: the ETag answered to this earlier case
		code   int
		cc     string
		cookie string // "kept", "dropped", or "" when it does not matter
	}{
		{"holder", h, "/lib/poster/" + hp + "/300.jpg", &api.Claims{Uid: uidA}, false, "", http.StatusOK, private, "kept"},
		{"holder, etag", h, "/lib/poster/" + hp + "/300.jpg", &api.Claims{Uid: uidA}, false, "holder", http.StatusNotModified, private, "kept"},
		{"stranger", h, "/lib/poster/" + hp + "/300.jpg", &api.Claims{Uid: uidB}, false, "", http.StatusNotFound, private, "kept"},
		{"stranger, etag", h, "/lib/poster/" + hp + "/300.jpg", &api.Claims{Uid: uidB}, false, "holder", http.StatusNotFound, private, "kept"},
		{"anonymous", h, "/lib/poster/" + hp + "/300.jpg", &api.Claims{}, false, "", http.StatusNotFound, private, "kept"},
		{"public, no source", h, "/lib/poster/" + hn + "/300.jpg", &api.Claims{}, false, "", http.StatusNotFound, public404, "dropped"},
		{"private, no source, holder", h, "/lib/poster/" + hpn + "/300.jpg", &api.Claims{Uid: uidA}, false, "", http.StatusNotFound, private, "kept"},
		{"private, no source, anonymous", h, "/lib/poster/" + hpn + "/300.jpg", &api.Claims{}, false, "", http.StatusNotFound, private, "kept"},
		{"unknown, no source", h, "/lib/poster/" + hv + "/300.jpg", &api.Claims{}, false, "", http.StatusNotFound, private, "kept"},
		{"banner", h, "/lib/poster/" + hp + "/og.jpg", &api.Claims{}, false, "", http.StatusOK, public, "dropped"},
		{"public", h, "/lib/poster/" + hq + "/300.jpg", &api.Claims{}, false, "", http.StatusOK, public, "dropped"},
		{"public, etag", h, "/lib/poster/" + hq + "/300.jpg", &api.Claims{}, false, "public", http.StatusNotModified, public, "dropped"},
		{"unknown, artwork", withArt, "/lib/poster/" + hu + "/300.jpg", &api.Claims{}, false, "", http.StatusOK, private, "kept"},
		{"unknown, artwork, etag", withArt, "/lib/poster/" + hu + "/300.jpg", &api.Claims{}, false, "unknown, artwork", http.StatusNotModified, private, "kept"},
		{"unknown, banner", h, "/lib/poster/" + hv + "/og.jpg", &api.Claims{}, false, "", http.StatusOK, public, "dropped"},
		// A ban is a decision, not an outage: no 500, no picture and no
		// banner, and nothing the edge would keep once the ban is lifted.
		{"banned", h, "/lib/poster/" + hb + "/300.jpg", &api.Claims{}, false, "", http.StatusNotFound, private, "kept"},
		{"banned, og", h, "/lib/poster/" + hb + "/og.jpg", &api.Claims{}, false, "", http.StatusNotFound, private, "kept"},
		{"banned, raw", h, "/lib/poster/raw/" + hb + "/300.jpg", &api.Claims{Uid: uidA}, true, "", http.StatusNotFound, private, "kept"},
		{"does not decode", h, "/lib/poster/" + hx + "/300.jpg", &api.Claims{}, false, "", http.StatusNotFound, private, "kept"},
		{"does not decode, og", h, "/lib/poster/" + hx + "/og.jpg", &api.Claims{}, false, "", http.StatusOK, public, "dropped"},
		{"cannot be read", h, "/lib/poster/" + hm + "/300.jpg", &api.Claims{}, false, "", http.StatusInternalServerError, private, ""},
		{"bad file", h, "/lib/poster/" + hq + "/x.png", &api.Claims{}, false, "", http.StatusInternalServerError, private, ""},
		{"rest-api down", restDown, "/lib/poster/" + hq + "/300.jpg", &api.Claims{}, false, "", http.StatusInternalServerError, private, ""},
		{"raw, anonymous", h, "/lib/poster/raw/" + hq + "/300.jpg", &api.Claims{}, false, "", http.StatusUnauthorized, private, ""},
		{"raw, stranger", h, "/lib/poster/raw/" + hp + "/300.jpg", &api.Claims{Uid: uidB}, true, "", http.StatusNotFound, private, "kept"},
		{"raw, holder", h, "/lib/poster/raw/" + hp + "/300.jpg", &api.Claims{Uid: uidA}, true, "", http.StatusOK, private, "kept"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var errs []*gin.Error
			r := gin.New()
			r.Use(func(gc *gin.Context) {
				ctx := context.WithValue(gc.Request.Context(), api.ClaimsContext{}, c.claims)
				if c.signed {
					ctx = context.WithValue(ctx, auth.UserContext{}, &models.User{UserID: uuid.NewV4()})
				}
				gc.Request = gc.Request.WithContext(ctx)
				// As the session middleware sets its cookie before any handler.
				gc.Header("Set-Cookie", "s=1")
				gc.Next()
				// What services/web.ErrorHandler logs as "request failed".
				errs = gc.Errors
			})
			r.GET("/lib/poster/:resource_id/:file", c.h.posterResource)
			r.GET("/lib/poster/raw/:resource_id/:file", c.h.posterResourceRaw)
			req := httptest.NewRequest(http.MethodGet, c.path, nil)
			if c.etagOf != "" {
				if etags[c.etagOf] == "" {
					t.Fatalf("no ETag from %q", c.etagOf)
				}
				req.Header.Set("If-None-Match", etags[c.etagOf])
			}
			w := httptest.NewRecorder()
			hook.Reset()
			r.ServeHTTP(w, req)
			res := w.Result()

			if res.StatusCode != c.code {
				t.Fatalf("status %d, want %d", res.StatusCode, c.code)
			}
			if c.code == http.StatusOK {
				if ct := http.DetectContentType(w.Body.Bytes()); ct != "image/jpeg" {
					t.Errorf("body is %s, want image/jpeg", ct)
				}
				etags[c.name] = res.Header.Get("ETag")
			}
			if got := res.Header.Get("Cache-Control"); got != c.cc {
				t.Errorf("Cache-Control %q, want %q", got, c.cc)
			}
			switch {
			case c.code == http.StatusNotFound:
				if len(errs) != 0 {
					t.Errorf("404 attached %v: logged as a failed request", errs[0])
				}
				if e := hook.LastEntry(); e == nil || e.Level != log.DebugLevel {
					t.Errorf("404 logged as %v, want one debug line", e)
				}
			case c.code >= http.StatusInternalServerError:
				if len(errs) == 0 {
					t.Error("500 attached no error: it would not be logged")
				}
			}
			switch cookie := res.Header.Get("Set-Cookie"); c.cookie {
			case "kept":
				if cookie == "" {
					t.Error("Set-Cookie dropped from an answer that is not cached")
				}
			case "dropped":
				if cookie != "" {
					t.Errorf("Set-Cookie %q on a public answer: the edge would not cache it", cookie)
				}
			}
		})
	}
}
