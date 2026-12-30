package models

type VideoMetadata struct {
	VideoID   string   `pg:"video_id,unique"`
	Title     string   `pg:"title"`
	Year      *int16   `pg:"year"`
	Plot      string   `pg:"plot"`
	PosterURL string   `pg:"poster_url"`
	Rating    *float64 `pg:"rating"`
	// Genres are services/genre slugs. nil is written as NULL, "not derived"
	// (a mapper without genre data); an empty slice as '{}', "derived, none".
	Genres []string `pg:"genres,array"`
	// OriginalTitle is the original-language title, where the mapper has
	// one (TMDB, Kinopoisk). The enrich title rules and the judge read it;
	// it is not stored.
	OriginalTitle string `pg:"-"`
	// Kind is what TMDB has the entry as, which may be a series for a film's
	// row. Empty from the other mappers; not stored.
	Kind ContentType `pg:"-"`
}
