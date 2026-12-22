package library

import (
	"net/http"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	"github.com/webtor-io/web-ui/handlers/library/helpers"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/jobs"
	"github.com/webtor-io/web-ui/services/api"
	co "github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/enrich"
	"github.com/webtor-io/web-ui/services/poster_resolver"
	"github.com/webtor-io/web-ui/services/template"
	"github.com/webtor-io/web-ui/services/thumbnail"
	"github.com/webtor-io/web-ui/services/tmdb"
	"github.com/webtor-io/web-ui/services/uploads"
	"github.com/webtor-io/web-ui/services/web"
)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.StringFlag{
			Name:   thumbnail.PosterCacheBucketFlag,
			Usage:  "aws poster cache bucket",
			EnvVar: "AWS_POSTER_CACHE_BUCKET",
		},
	)
}

type Handler struct {
	tb                  template.Builder[*web.Context]
	api                 *api.Api
	pg                  *cs.PG
	jobs                *j.Jobs
	cl                  *http.Client
	s3Cl                *cs.S3Client
	enricher            *enrich.Enricher
	thumbnail           *thumbnail.Service
	posterResolver      *poster_resolver.Service
	posterCacheS3Bucket string
	// tmdbImageBaseURL is where cast photos are fetched from (person_photo.go).
	tmdbImageBaseURL string
	// uploads counts My files' quota; nil where uploads are off.
	uploads *uploads.Service
	// webdav: WebDAV is on here, so the empty list of collections says that
	// collections/ is empty there too.
	webdav bool
	// links holds the guest library (links.Guest) and says what a visitor
	// without an account may open, and so save.
	links session.ResourceLinks
}

func RegisterHandler(c *cli.Context, r *gin.Engine, tm *template.Manager[*web.Context], api *api.Api, pg *cs.PG, jobs *j.Jobs, cl *http.Client, s3Cl *cs.S3Client, en *enrich.Enricher, thumb *thumbnail.Service, up *uploads.Service, links session.ResourceLinks) {
	bucket := c.String(thumbnail.PosterCacheBucketFlag)
	h := &Handler{
		tb: tm.MustRegisterViews("library/*").
			WithHelper(helpers.NewStarsHelper()).
			WithHelper(helpers.NewMenuHelper()).
			WithHelper(helpers.NewSortHelper()).
			WithHelper(helpers.NewVideoContentHelper()).
			WithLayout("main"),
		api:                 api,
		pg:                  pg,
		jobs:                jobs,
		cl:                  cl,
		s3Cl:                s3Cl,
		enricher:            en,
		thumbnail:           thumb,
		posterResolver:      poster_resolver.New(s3Cl, pg, cl, thumb, api, bucket),
		posterCacheS3Bucket: bucket,
		tmdbImageBaseURL:    tmdb.ImageBaseURL(c),
		uploads:             up,
		webdav:              !c.Bool(co.DisableWebDAVFlag),
		links:               links,
	}
	lg := r.Group("/lib")
	lg.GET("/", h.index)
	lg.GET("/:type", h.index)
	plg := lg.Group("")
	plg.Use(cors.New(cors.Config{
		AllowOrigins: []string{"*"},
		AllowMethods: []string{"GET"},
	}))
	plg.GET("/:type/poster/:imdb_id/:file", h.poster)
	plg.GET("/poster/:resource_id/:file", h.posterResource)
	plg.GET("/poster/raw/:resource_id/:file", h.posterResourceRaw)
	plg.GET("/episode/still/:video_id/:season/:episode/:file", h.still)
	plg.GET("/person/photo/:name/:file", h.personPhoto)
	lg.POST("/add", h.add)
	lg.POST("/remove", h.remove)
	cg := lg.Group("/collections")
	cg.POST("/new", h.collectionNew)
	cg.POST("/rename", h.collectionRename)
	cg.POST("/delete", h.collectionDelete)
	cg.POST("/add", h.collectionAdd)
	cg.POST("/remove", h.collectionRemove)
}
