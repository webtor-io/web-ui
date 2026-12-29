package stremio

import (
	"context"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/reward"
)

// titles is what the handlers need from the rewards: whether a free account
// plays a title on a trial, and the choice of one. nil: no trial titles.
type titles interface {
	Title(ctx context.Context, u *auth.User, d *claims.Data, contentID string) (*reward.Title, error)
	ChooseTitle(ctx context.Context, u *auth.User, d *claims.Data, contentID string) (string, error)
}

// readTitle is where the account stands with a title ("": with none in
// particular), nil when that could not be read: the addon then answers as
// without trials.
func (s *Handler) readTitle(ctx context.Context, u *auth.User, d *claims.Data, contentID string) *reward.Title {
	if s.titles == nil {
		return nil
	}
	t, err := s.titles.Title(ctx, u, d, contentID)
	if err != nil {
		log.WithError(err).WithField("title", contentID).Warn("failed to read the trial title")
		return nil
	}
	return t
}

// titleClaims are the request's claims for the link of a trial title: at the
// trial's speed (0 leaves the tier's), and for this torrent alone, since
// torrent-http-proxy refuses such a token on any other. It compares the hash as
// it is written, and rest-api writes it in lower case. The role stays: it picks
// the node, not the speed. A copy, for the request's own are read after this.
func titleClaims(c *api.Claims, hash string, rate uint64) *api.Claims {
	cp := *c
	cp.Hash = strings.ToLower(hash)
	if rate > 0 {
		cp.Rate = strconv.FormatUint(rate, 10) + "M"
	}
	return &cp
}
