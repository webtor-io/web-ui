package main

import (
	"net/http"
	"time"

	"github.com/urfave/cli"
	cs "github.com/webtor-io/common-services"
	ac "github.com/webtor-io/web-ui/services/ai_client"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/common"
	enr "github.com/webtor-io/web-ui/services/enrich"
	ku "github.com/webtor-io/web-ui/services/kinopoisk_unofficial"
	"github.com/webtor-io/web-ui/services/omdb"
	rec "github.com/webtor-io/web-ui/services/recommendations"
	"github.com/webtor-io/web-ui/services/tmdb"
)

func configureEnricher(f []cli.Flag) []cli.Flag {
	f = tmdb.RegisterFlags(f)
	f = omdb.RegisterFlags(f)
	f = ku.RegisterFlags(f)
	f = enr.RegisterFlags(f)
	return f
}

func configureRecommendations(f []cli.Flag) []cli.Flag {
	return rec.RegisterFlags(f)
}

func makeEnricher(c *cli.Context, cl *http.Client, pg *cs.PG, sapi *api.Api, aiCl ac.Client) *enr.Enricher {
	var mdMappers []enr.MetadataMapper
	var epMappers []enr.EpisodeMapper

	cl = &http.Client{Transport: &outageGuard{next: cl.Transport}, Timeout: 20 * time.Second}

	// Setting TMDB API (first priority)
	tmdbApi := tmdb.New(c, cl)

	// Setting TMDB Mapper
	tmdbMapper := enr.NewTMDB(pg, tmdbApi)
	if tmdbMapper != nil {
		mdMappers = append(mdMappers, tmdbMapper)

		// Setting TMDB Episode Mapper
		tmdbEp := enr.NewTMDBEpisodes(tmdbMapper)
		if tmdbEp != nil {
			epMappers = append(epMappers, tmdbEp)
		}
	}

	// Setting OMDB API
	omdbApi := omdb.New(c, cl)

	// Setting OMDB Mapper
	om := enr.NewOMDB(pg, omdbApi)
	if om != nil {
		mdMappers = append(mdMappers, om)
	}

	// Setting Kinopoisk Unofficial API
	kpuApi := ku.New(c, cl)

	// Setting Kinopoisk Unofficial Mapper
	kpu := enr.NewKinopoiskUnofficial(pg, kpuApi)
	if kpu != nil {
		mdMappers = append(mdMappers, kpu)
	}

	// Setting AI Resolver — last-resort identifier when every title-search
	// provider misses, the reader of film packs and the judge of doubtful
	// matches. Returns nil when the feature flag is off or the shared AI
	// client is missing; the Enricher then skips all three.
	aiResolver := enr.New(c, aiCl, pg)

	// Setting Enricher
	en := enr.NewEnricher(pg, sapi, mdMappers, epMappers, aiResolver)
	en.Known = common.DemoFilms(c)
	return en
}
