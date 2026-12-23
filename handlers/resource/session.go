package resource

import (
	"github.com/gin-gonic/gin"
	"github.com/webtor-io/web-ui/handlers/session"
	"github.com/webtor-io/web-ui/models"
)

// hasAccessPermission is USE_DIRECT_LINKS=false's check: the resource was
// added in this session, or is in the visitor's library: the signed-in
// user's, or else the guest library.
func (s *Handler) hasAccessPermission(c *gin.Context, args *GetArgs) bool {
	if session.AddedResource(c, args.ID) {
		return true
	}
	if !args.User.HasAuth() {
		return s.links.GuestSaved(c, args.ID)
	}
	db := s.pg.Get()
	if db == nil {
		return false
	}
	inLibrary, err := models.IsInLibrary(c.Request.Context(), db, args.User.ID, args.ID)
	return err == nil && inLibrary
}
