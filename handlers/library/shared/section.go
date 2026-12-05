package shared

type SectionType string

const (
	SectionTypeTorrents SectionType = "torrents"
	SectionTypeMovies   SectionType = "movies"
	SectionTypeSeries   SectionType = "series"
	SectionTypeUploads  SectionType = "uploads"
	SectionTypeLinks    SectionType = "links"
)
