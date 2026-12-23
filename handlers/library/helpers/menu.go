package helpers

import (
	"slices"

	"github.com/webtor-io/web-ui/handlers/library/shared"
)

type MenuItem struct {
	Title     shared.SectionType
	TargetURL string
	Active    bool
	// HideEmpty: in the menu only while it has rows or is the open tab.
	HideEmpty bool
	// Account: only in the menu of a signed-in user.
	Account bool
}

// MenuGroup is a button of the menu's first row; its Items are the second
// row while it is Active. The button leads to Items[0].
type MenuGroup struct {
	Title  string // library.group.<Title>
	Items  []MenuItem
	Active bool
}

type Menu []MenuGroup

// baseMenu: each section in exactly one group, so the group is derived from
// the section and the URLs stay flat (docs/library.md).
var baseMenu = Menu{
	{Title: "source", Items: []MenuItem{
		{Title: shared.SectionTypeAll, TargetURL: "/lib/"},
		{Title: shared.SectionTypeTorrents, TargetURL: "/lib/torrents"},
		{Title: shared.SectionTypeUploads, TargetURL: "/lib/uploads", Account: true},
		{Title: shared.SectionTypeLinks, TargetURL: "/lib/links", HideEmpty: true},
	}},
	{Title: "media", Items: []MenuItem{
		{Title: shared.SectionTypeMovies, TargetURL: "/lib/movies"},
		{Title: shared.SectionTypeSeries, TargetURL: "/lib/series"},
		{Title: shared.SectionTypeClips, TargetURL: "/lib/clips", HideEmpty: true},
		{Title: shared.SectionTypeOther, TargetURL: "/lib/other", HideEmpty: true},
	}},
	// One item: the list. An open collection is the second pill of the row,
	// drawn by library/menu from IndexData.Collection, not an item here.
	{Title: "collections", Items: []MenuItem{
		{Title: shared.SectionTypeCollections, TargetURL: "/lib/collections", Account: true},
	}},
}

type MenuHelper struct{}

func NewMenuHelper() *MenuHelper {
	return &MenuHelper{}
}

func (s *MenuHelper) MakeMenu(args *shared.IndexArgs) Menu {
	// Copies, the groups and their items: both are shared by every request,
	// and marking in place let concurrent renders show each other's tab
	// (the same bug as MakeSort's).
	m := slices.Clone(baseMenu)
	for i := range m {
		m[i].Items = slices.Clone(m[i].Items)
		if args.Guest {
			m[i].Items = slices.DeleteFunc(m[i].Items, func(it MenuItem) bool { return it.Account })
		}
		for j := range m[i].Items {
			if m[i].Items[j].Title == args.Section {
				m[i].Items[j].Active = true
				m[i].Active = true
			}
		}
	}
	return slices.DeleteFunc(m, func(g MenuGroup) bool { return len(g.Items) == 0 })
}
