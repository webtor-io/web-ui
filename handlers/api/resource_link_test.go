package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	restapi "github.com/webtor-io/web-ui/services/api"
)

// A resource opened from a link to a media file keeps rest-api's link field
// in the JSON API's answers, on a store and on a read; a torrent has none.
func TestResourceJSONCarriesTheLink(t *testing.T) {
	const id = "a71016d624820123456789abcdef0123456789ab"
	const hash = "0123456789abcdef0123456789abcdef01234567"
	fph := strings.Repeat("cd", 32)
	body := `{"id":"` + id + `","name":"b.mp4","link":{"kind":"direct","host":"files.example.org","fp":"` +
		strings.Repeat("ab", 32) + `","fph":"` + fph + `","secure":true,"strong":true}}`
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/resource/"+hash {
			_, _ = w.Write([]byte(`{"id":"` + hash + `","name":"t"}`))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()
	hd := newRestAPIHandler(t, upstream)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), restapi.ClaimsContext{}, &restapi.Claims{}))
		c.Next()
	})
	r.POST("/resource", hd.postResource)
	r.GET("/resource/:resource_id", hd.getResource)
	do := func(method, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader("https://files.example.org/a/b.mp4")))
		return w
	}
	for _, w := range []*httptest.ResponseRecorder{do(http.MethodPost, "/resource"), do(http.MethodGet, "/resource/"+id)} {
		var res struct {
			ID   string `json:"id"`
			Link *struct {
				Host   string `json:"host"`
				Fph    string `json:"fph"`
				Strong bool   `json:"strong"`
			} `json:"link"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 || res.Link == nil ||
			res.Link.Host != "files.example.org" || res.Link.Fph != fph || !res.Link.Strong {
			t.Errorf("status %d body %s", w.Code, w.Body.String())
		}
	}
	if w := do(http.MethodGet, "/resource/"+hash); w.Code != 200 || strings.Contains(w.Body.String(), `"link"`) {
		t.Errorf("a torrent: status %d body %s", w.Code, w.Body.String())
	}
}
