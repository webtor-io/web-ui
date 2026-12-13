package helpers

import (
	"slices"

	"github.com/webtor-io/web-ui/handlers/library/shared"
	"github.com/webtor-io/web-ui/models"
)

type SortHelper struct{}

func NewSortHelper() *SortHelper {
	return &SortHelper{}
}

type SortOption struct {
	SortType models.SortType
	Title    string
	Value    int
	Selected bool
}

type Sort []SortOption

func NewSort(sortTypes ...models.SortType) Sort {
	var sort Sort
	for _, sortType := range sortTypes {
		sort = append(sort, SortOption{
			SortType: sortType,
			Title:    sortType.String(),
			Value:    int(sortType),
		})
	}
	return sort

}

var videoSort = NewSort(
	models.SortTypeRecentlyAdded, models.SortTypeYear,
	models.SortTypeRating, models.SortTypeName,
)

var rowSort = NewSort(models.SortTypeRecentlyAdded, models.SortTypeName)

var sorts = map[shared.SectionType]Sort{
	shared.SectionTypeAll:      rowSort,
	shared.SectionTypeTorrents: rowSort,
	shared.SectionTypeClips:    rowSort,
	shared.SectionTypeOther:    rowSort,
	shared.SectionTypeMovies:   videoSort,
	shared.SectionTypeSeries:   videoSort,
	shared.SectionTypeUploads:  NewSort(models.SortTypeRecentlyAdded, models.SortTypeRecentlyUpdated, models.SortTypeName),
	shared.SectionTypeLinks:    rowSort,
	// A collection's rows; "added" is when a row was put in it.
	shared.SectionTypeCollections: rowSort,
}

func (s *SortHelper) MakeSort(args *shared.IndexArgs) *Sort {
	// A copy: the options are shared by every request, and marking the
	// selected one in place let concurrent renders show each other's sort.
	sort := slices.Clone(sorts[args.Section])
	for k, opt := range sort {
		sort[k].Selected = opt.SortType == args.Sort
	}
	return &sort
}
