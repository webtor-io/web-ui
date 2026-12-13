package user_video_status

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/auth"
	sc "github.com/webtor-io/web-ui/services/common"
	uvs "github.com/webtor-io/web-ui/services/user_video_status"
)

// Without JS a watched toggle (partials/library/video_list.html,
// partials/user_video_status/movie_button.html) is a plain post: the token in
// its body, no X-Return-Url. Through the real CSRF check the mark is saved,
// and the viewer comes back to the page they pressed it on (the Referer, as
// web.ReturnURL reads it) -- not to /library/movie/:id/?..., which no page
// answers.
func TestWatchedToggleWithoutJS(t *testing.T) {
	db := pgtest.Start(t)
	ctx := context.Background()
	mu, _, err := models.GetOrCreateUser(ctx, db, "viewer@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := cli.NewApp()
	app.Flags = session.RegisterFlags([]cli.Flag{cli.StringFlag{Name: sc.SessionSecretFlag}, cli.StringFlag{Name: sc.DomainFlag}})
	app.Action = func(c *cli.Context) error { return session.RegisterHandler(c, r, nil) }
	if err := app.Run([]string{"x", "--" + sc.SessionSecretFlag, "0123456789abcdef0123456789abcdef", "--" + sc.DomainFlag, "http://example.com"}); err != nil {
		t.Fatal(err)
	}
	r.GET("/page", func(c *gin.Context) { c.String(http.StatusOK, session.GetFromContext(c).CSRF) })
	RegisterHandler(r, uvs.New(db))

	do := func(method, path string, form url.Values, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Referer", "http://example.com/ru/lib/movies?sort=2")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		req = req.WithContext(context.WithValue(req.Context(), auth.UserContext{}, mu))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	page := do(http.MethodGet, "/page", nil, "")
	var cookie string
	for _, c := range page.Result().Cookies() {
		cookie = c.Name + "=" + c.Value
	}
	if page.Code != http.StatusOK || cookie == "" {
		t.Fatalf("page: %d, cookies %v", page.Code, page.Result().Cookies())
	}
	for _, a := range []string{"mark", "unmark"} {
		w := do(http.MethodPost, "/library/movie/tt0111161/"+a, url.Values{"_csrf": {page.Body.String()}}, cookie)
		loc, err := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusFound || err != nil || loc.Path != "/ru/lib/movies" || loc.Query().Get("sort") != "2" || loc.Query().Get("status") != "success" {
			t.Errorf("%s: %d %q, want 302 back to /ru/lib/movies?sort=2 with status=success", a, w.Code, w.Header().Get("Location"))
		}
		st, err := models.GetMovieStatus(ctx, db, mu.UserID, "tt0111161")
		if err != nil || (st != nil) != (a == "mark") {
			t.Errorf("after %s: status %+v, %v", a, st, err)
		}
	}
}
