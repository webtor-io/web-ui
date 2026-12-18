package example

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/embed"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/web"
	"github.com/yargevad/filepathx"
)

type Handler struct {
	tb       template.Builder[*web.Context]
	examples Examples
}

type Example struct {
	Name string
}

type Examples []Example

// needs is what an example plays besides DEMO_MAGNET; without it the
// example is left out: not listed, 404.
var needs = map[string]struct{ flag, env string }{
	"torrent_url":   {common.DemoTorrentFlag, "DEMO_TORRENT"},
	"path":          {common.DemoFileFlag, "DEMO_FILE"},
	"pwd_with_file": {common.DemoFileFlag, "DEMO_FILE"},
	"imdb":          {common.DemoIMDBIDFlag, "DEMO_IMDB_ID"},
}

// RegisterHandler mounts /embed/example where embeds are served and
// DEMO_MAGNET, the torrent every example plays, is set; it says at start
// which examples are off and why.
func RegisterHandler(c *cli.Context, r *gin.Engine, tm *template.Manager[*web.Context]) {
	if !embed.Enabled(c) {
		return
	}
	if c.String(common.DemoMagnetFlag) == "" {
		log.Info("embed examples: off, DEMO_MAGNET is empty")
		return
	}
	g, err := filepathx.Glob("templates/views/embed/example/*")
	if err != nil {
		panic(err)
	}
	examples := Examples{}
	var off []string
	for _, f := range g {
		name := strings.TrimSuffix(filepath.Base(f), ".html")
		if n, ok := needs[name]; ok && c.String(n.flag) == "" {
			off = append(off, name+" ("+n.env+" is empty)")
			continue
		}
		examples = append(examples, Example{Name: name})
	}
	if len(off) == 0 {
		log.Info("embed examples: on")
	} else {
		log.Info("embed examples: on, but " + strings.Join(off, ", ") + " off")
	}

	h := &Handler{
		tb:       tm.MustRegisterViews("embed/example/*").WithLayout("embed/example"),
		examples: examples,
	}
	r.GET("/embed/example/:name", h.get)
	r.GET("/embed/example", h.exampleIndex)
}

type Data struct {
}

func (s *Handler) get(c *gin.Context) {
	name := c.Param("name")
	if !slices.Contains(s.examples, Example{Name: name}) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	s.tb.Build("embed/example/"+name).HTML(http.StatusOK, web.NewContext(c).WithData(&Data{}))
}

func (s *Handler) exampleIndex(c *gin.Context) {
	s.tb.Build("embed/example/index").HTML(http.StatusOK, web.NewContext(c).WithData(s.examples))
}
