package helpers

import (
	"slices"
	"testing"

	"github.com/webtor-io/web-ui/handlers/library/shared"
)

// The menu is shared by every request; marking one request's tab and group
// must not show through in the next request's menu.
func TestMakeMenuDoesNotShareActive(t *testing.T) {
	h := NewMenuHelper()
	h.MakeMenu(&shared.IndexArgs{Section: shared.SectionTypeClips})
	all := h.MakeMenu(&shared.IndexArgs{Section: shared.SectionTypeAll})
	for _, g := range all {
		if g.Active != (g.Title == "source") {
			t.Errorf("group %s: active=%v after another request's MakeMenu", g.Title, g.Active)
		}
		for _, it := range g.Items {
			if it.Active != (it.Title == shared.SectionTypeAll) {
				t.Errorf("%s: active=%v after another request's MakeMenu", it.Title, it.Active)
			}
		}
	}
}

// Every section is in exactly one group, the one marked active with it.
func TestMakeMenuGroupOfSection(t *testing.T) {
	h := NewMenuHelper()
	for section, group := range map[shared.SectionType]string{
		shared.SectionTypeAll:      "source",
		shared.SectionTypeTorrents: "source",
		shared.SectionTypeUploads:  "source",
		shared.SectionTypeLinks:    "source",
		shared.SectionTypeMovies:   "media",
		shared.SectionTypeSeries:   "media",
		shared.SectionTypeClips:    "media",
		shared.SectionTypeOther:    "media",
	} {
		var active []string
		n := 0
		for _, g := range h.MakeMenu(&shared.IndexArgs{Section: section}) {
			if g.Active {
				active = append(active, g.Title)
			}
			for _, it := range g.Items {
				if it.Active {
					n++
				}
			}
		}
		if len(active) != 1 || active[0] != group || n != 1 {
			t.Errorf("%s: active groups %v, %d active tabs; want [%s] and 1", section, active, n, group)
		}
	}
}

// A guest's menu has no My files and no Collections, and the next account's
// menu has them again.
func TestMakeMenuOfAGuest(t *testing.T) {
	h := NewMenuHelper()
	list := func(guest bool) (out []string) {
		for _, g := range h.MakeMenu(&shared.IndexArgs{Section: shared.SectionTypeAll, Guest: guest}) {
			for _, it := range g.Items {
				out = append(out, g.Title+"/"+string(it.Title))
			}
		}
		return
	}
	guest := []string{"source/all", "source/torrents", "source/links", "media/movies", "media/series", "media/clips", "media/other"}
	if got := list(true); !slices.Equal(got, guest) {
		t.Errorf("guest: %v", got)
	}
	account := append(slices.Insert(slices.Clone(guest), 2, "source/uploads"), "collections/collections")
	if got := list(false); !slices.Equal(got, account) {
		t.Errorf("account: %v", got)
	}
}
