package shared

type SectionType string

const (
	// SectionTypeAll is every row, the default of /lib/.
	SectionTypeAll      SectionType = "all"
	SectionTypeTorrents SectionType = "torrents"
	SectionTypeMovies   SectionType = "movies"
	SectionTypeSeries   SectionType = "series"
	SectionTypeUploads  SectionType = "uploads"
	SectionTypeLinks    SectionType = "links"
	SectionTypeClips    SectionType = "clips"
	SectionTypeOther    SectionType = "other"
	// SectionTypeCollections is the user's collections (/lib/collections),
	// or one of them (?c=<id>): a group of its own, not a filter of rows.
	SectionTypeCollections SectionType = "collections"
)
