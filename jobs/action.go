package j

import (
	"context"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/webtor-io/web-ui/jobs/scripts"
	m "github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/web"

	"github.com/webtor-io/web-ui/services/job"
)

// vaultKeyTimeout bounds the Vault read of the action key; past it the key
// is VaultKey's "unknown" and the job runs. Every start waits for it,
// anonymous ones included, and the read is one primary-key select. A free
// account's video waits as long for its try (graceFor).
const vaultKeyTimeout = time.Second

func (s *Jobs) Action(c *web.Context, resourceID string, itemID string, action string, settings *m.StreamSettings, purge bool, vsud *m.VideoStreamUserData, forceSlow bool, debug string, archiveFormat string, selectedPaths []string) (j *job.Job, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	warmup := s.warmup // a copy: the embed's starts share s.warmup
	warmup.FreeCopy = s.freeCopy(c, resourceID)
	as, id := scripts.Action(s.tb, s.api, s.i18n, s.userSubtitles, s.thumbnail, s.enricher, s.prefs, s.cacheIndex, c, resourceID, itemID, action, settings, nil, vsud, warmup, s.graceFor(c, resourceID, itemID, action), forceSlow, purge, debug, archiveFormat, selectedPaths, s.vaultKey(resourceID))
	j = s.q.GetOrCreate(action).Enqueue(ctx, cancel, id, as, purge, s.errorFormatter(c))
	return
}

// vaultKey reads the resource's Vault row, the read the resource page's badge
// makes (vault.GetResource: one primary-key select, no cache).
func (s *Jobs) vaultKey(resourceID string) string {
	if s.vault == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), vaultKeyTimeout)
	defer cancel()
	res, err := s.vault.GetResource(ctx, resourceID)
	if err != nil {
		log.WithError(err).WithField("resource_id", resourceID).Warn("vault read for the action job key failed")
	}
	return scripts.VaultKey(res, err, time.Now())
}
