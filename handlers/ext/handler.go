package ext

import (
	"github.com/gin-gonic/gin"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
	"net/http"
	"strconv"
)

type Handler struct {
	tb template.Builder[*web.Context]
	// links is MAGNET_LINKS_REQUIRE_SIGN_IN: who may follow /ext/magnet.
	links session.ResourceLinks
}

func RegisterHandler(r *gin.Engine, tm *template.Manager[*web.Context], links session.ResourceLinks) {
	h := &Handler{
		tb:    tm.MustRegisterViews("ext/*"),
		links: links,
	}
	r.GET("/ext/download", h.download)
	r.GET("/ext/magnet", h.magnet)
}

type DownloadData struct {
	DownloadID int
}

func (s *Handler) download(c *gin.Context) {
	i, err := strconv.Atoi(c.Query("id"))

	if err != nil {
		log.WithError(err).Error("failed to parse download id")
		c.AbortWithStatus(http.StatusBadRequest)
	}

	d := DownloadData{
		DownloadID: i,
	}
	s.tb.Build("ext/download").HTML(http.StatusOK, web.NewContext(c).WithData(d))
}

type MagnetData struct {
	Magnet string
}

// magnet is the page that loads a magnet the browser extension (and /show,
// which redirects here) caught a click on: it submits it to POST / itself.
func (s *Handler) magnet(c *gin.Context) {
	magnet := c.Query("url")
	hash, _, err := common.ResolveQueryHash(magnet)
	// "link:<id>" opens a web link's new version on POST /, which reads it
	// before looking for an infohash; ResolveQueryHash finds the ID as one.
	if _, ok := common.LinkVersionQuery(magnet); ok {
		err = common.ErrQueryWebPage
	}
	// The page submits url to POST / by itself, so any site could send a
	// visitor here to add a web link (LINKS) in their name: a link goes home
	// without the page, with the form's refusal of it (error.webpage_url,
	// error.torrent_url). A magnet and a bare infohash (/show?magnet=) do not.
	if errors.Is(err, common.ErrQueryWebPage) || errors.Is(err, common.ErrQueryTorrentURL) {
		web.RedirectWithErrorAndPath(c, "/", common.RefusedQuery(err, magnet))
		return
	}
	// The same rule as the /magnet:?… route, or a change of prefix would get
	// around it (MAGNET_LINKS_REQUIRE_SIGN_IN). One without a readable
	// infohash renders as before: POST / answers it.
	if err == nil && !s.links.MayFollowMagnet(c, hash) {
		web.SignInFirst(c, "magnet", "ext", session.ReasonMagnetLinks)
		return
	}

	d := MagnetData{
		Magnet: magnet,
	}
	s.tb.Build("ext/magnet").HTML(http.StatusOK, web.NewContext(c).WithData(d))
}
