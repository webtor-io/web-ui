package session

import (
	"slices"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

// resourcesKey holds the infohashes this browser session added itself (the
// form's POST / and the /magnet:?… route), the last 50.
const resourcesKey = "resources"

// AddResource records that this session added the torrent id.
func AddResource(c *gin.Context, id string) {
	s := sessions.Default(c)
	ids, _ := s.Get(resourcesKey).([]string)
	if slices.Contains(ids, id) {
		return
	}
	// Bounded so the list cannot crowd out the rest of the session.
	ids = append(ids, id)
	if len(ids) > 50 {
		ids = ids[len(ids)-50:]
	}
	s.Set(resourcesKey, ids)
	_ = s.Save()
}

// AddedResource says this session added the torrent id itself.
func AddedResource(c *gin.Context, id string) bool {
	ids, _ := sessions.Default(c).Get(resourcesKey).([]string)
	return slices.Contains(ids, id)
}
