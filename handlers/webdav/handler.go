package webdav

import (
	"context"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/common"
	j "github.com/webtor-io/web-ui/jobs"
	at "github.com/webtor-io/web-ui/services/access_token"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	co "github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/libfs"
	"github.com/webtor-io/web-ui/services/metrics"
	"github.com/webtor-io/web-ui/services/web"
	webdav "github.com/webtor-io/web-ui/services/webdav"
)

type Handler struct {
	pg   *cs.PG
	at   *at.AccessToken
	sapi *api.Api
	wh   *webdav.Handler
}

func RegisterHandler(c *cli.Context, r *gin.Engine, pg *cs.PG, at *at.AccessToken, sapi *api.Api, jobs *j.Jobs) {
	if c.Bool(co.DisableWebDAVFlag) {
		return
	}
	wh := &webdav.Handler{FileSystem: fileSystem(pg, sapi, jobs)}
	h := &Handler{
		pg:   pg,
		at:   at,
		sapi: sapi,
		wh:   wh,
	}

	gr := r.Group("/webdav")
	gr.Use(auth.HasAuth)
	gr.Use(claims.IsPaid)
	gr.POST("/url/generate", h.generateUrl)
	gr.POST("/url/regenerate", h.regenerateUrl)

	// WebDAV protocol routes - these require token-based authentication
	grapi := gr.Group("")
	grapi.Use(at.HasScope("webdav:read", "webdav:write"))
	grapi.Match(common.AnyMethods, "/fs/*rest", h.handleWebDAV)
}

// fileSystem is WebDAV's tree. It is shared with S3 (services/libfs), but
// for collections/, which is WebDAV's alone for now; WebDAV adds the prefix
// split, because its URLs reach us as /s/<code>/webdav/… and every href in
// the response has to be echoed back with that prefix intact.
func fileSystem(pg *cs.PG, sapi *api.Api, jobs *j.Jobs) *PrefixDirectory {
	return &PrefixDirectory{
		Separator: "webdav",
		Inner:     libfs.New(pg, sapi, jobs, metrics.CollectionSurfaceWebDAV),
	}
}

func (s *Handler) generateUrl(c *gin.Context) {
	_, err := s.at.Generate(c, "webdav", []string{"webdav:read", "webdav:write"})
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to generate webdav url"))
		return
	}
	web.RedirectWithSuccessAndMessage(c, "toast.webdavUrlGenerated")
}

// regenerateUrl rotates the WebDAV token. Any drive already mounted with the
// previous URL stops authenticating — the UI gates it behind a confirm.
func (s *Handler) regenerateUrl(c *gin.Context) {
	_, err := s.at.Regenerate(c, "webdav", []string{"webdav:read", "webdav:write"})
	if err != nil {
		_ = c.AbortWithError(http.StatusInternalServerError, errors.Wrap(err, "failed to regenerate webdav url"))
		return
	}
	web.RedirectWithSuccessAndMessage(c, "toast.webdavUrlRegenerated")
}

func (s *Handler) handleWebDAV(c *gin.Context) {
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), web.Context{}, web.NewContext(c)))
	u, err := url.Parse(c.Request.RequestURI)
	if err != nil {
		_ = c.AbortWithError(http.StatusBadRequest, errors.Wrap(err, "failed to parse webdav request uri"))
		return
	}
	c.Request.URL.Path = u.Path
	s.wh.ServeHTTP(c.Writer, c.Request)
}
