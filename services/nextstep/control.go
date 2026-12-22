package nextstep

import (
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
	"github.com/webtor-io/web-ui/services/umami"
)

const (
	ArmTreatment = "treatment"
	ArmControl   = "control"
)

// Bucket is 0-99 for a browser's session id, -1 without one. The salt is
// ours: winback splits by user_id, this splits by browser, and one salt per
// experiment keeps the two independent. The bucket cannot be recomputed from
// Umami, which keeps a UUID v5 of the sid, so it is sent as nx_bucket.
func Bucket(sid string) int {
	if sid == "" {
		return -1
	}
	sum := md5.Sum([]byte("nextstep-v1:" + sid))
	n, _ := strconv.ParseUint(hex.EncodeToString(sum[:])[:7], 16, 32)
	return int(n % 100)
}

// Control holds the control share. A nil *Control means no control group.
type Control struct {
	pct, pctAfter int
	switchAt      time.Time // zero: the share is pct always
}

// NewControl returns nil, nil when the gate is closed or the share is 0, and
// an error when a value is wrong, on any instance.
func NewControl(c *cli.Context) (*Control, error) {
	pct := c.Int(controlPctFlag)
	if pct < 0 || pct > 100 {
		return nil, fmt.Errorf("NEXT_STEP_CONTROL_PCT must be 0-100, got %d", pct)
	}
	k := &Control{pct: pct, pctAfter: pct}
	if s := c.String(controlSwitchAtFlag); s != "" {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			return nil, fmt.Errorf("NEXT_STEP_CONTROL_SWITCH_AT must be RFC 3339: %w", err)
		}
		k.switchAt = at
		k.pctAfter = c.Int(controlPctAfterFlag)
		if k.pctAfter < 0 || k.pctAfter > pct {
			return nil, fmt.Errorf("NEXT_STEP_CONTROL_PCT_AFTER must be 0-%d (not above NEXT_STEP_CONTROL_PCT), got %d", pct, k.pctAfter)
		}
	}
	f := log.Fields{"pct": pct}
	if !k.switchAt.IsZero() {
		f["pct_after"] = k.pctAfter
		f["switch_at"] = k.switchAt.Format(time.RFC3339)
	}
	var missing []string
	if pct == 0 {
		missing = append(missing, "NEXT_STEP_CONTROL_PCT")
	}
	if !c.Bool(umami.UseFlag) || c.String(umami.WebsiteIDFlag) == "" || c.String(umami.HostUrlFlag) == "" {
		missing = append(missing, "umami (USE_UMAMI, UMAMI_WEBSITE_ID, UMAMI_HOST_URL)")
	}
	if !common.SessionRedisConfigured(c) {
		missing = append(missing, "redis session store (REDIS_MASTER_SERVICE_HOST)")
	}
	if len(missing) > 0 {
		log.WithFields(f).WithField("missing", strings.Join(missing, ", ")).Info("next steps control is off")
		return nil, nil
	}
	log.WithFields(f).Info("next steps control")
	return k, nil
}

// Arm is control for a bucket under the share in force at now: pct before
// switchAt, pctAfter from it on. Without a switchAt the share is pct always.
// No control or no bucket: treatment.
func (k *Control) Arm(bucket int, now time.Time) string {
	if k == nil || bucket < 0 {
		return ArmTreatment
	}
	p := k.pct
	if !k.switchAt.IsZero() && !now.Before(k.switchAt) {
		p = k.pctAfter
	}
	if bucket < p {
		return ArmControl
	}
	return ArmTreatment
}
