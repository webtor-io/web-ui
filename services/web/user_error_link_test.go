package web

import (
	"testing"

	"github.com/pkg/errors"
	"github.com/webtor-io/web-ui/services/api"
)

// Each link_* code rest-api names reads its own text under its family's
// heading (docs/user_errors.md, "Links").
func TestClassifyLinkError(t *testing.T) {
	en := englishMessages(t)
	for _, c := range []struct {
		code       string
		status     int
		key, title string
	}{
		{"link_none", 422, "link.none", "link.title"},
		{"link_listing", 422, "link.listing", "link.title"},
		{"link_several", 422, "link.several", "link.title"},
		{"link_protected", 422, "link.protected", "link.title"},
		{"link_refused", 422, "link.refused", "link.title"},
		{"link_timeout", 422, "link.timeout", "link.title"},
		{"link_local", 422, "link.local", "link.title"},
		{"link_file", 422, "link.file", "link.title"},
		{"link_cloud", 422, "link.cloud", "link.title"},
		{"link_platform", 422, "link.platform", "link.title"},
		{"link_signed", 422, "link.signed", "link.title"},
		{"link_door", 403, "link.door", "link.title"},
		{"link_rate", 429, "link.rate", "link.titleWait"},
		{"link_busy", 429, "link.busy", "link.titleWait"},
		{"link_norange", 422, "link.norange", "link.title"},
		{"link_type", 422, "link.type", "link.title"},
		{"link_changed", 422, "link.changed", "link.title"},
		{"link_blocked", 403, "link.blocked", "link.title"},
		{"link_gone", 422, "link.gone", "link.title"},                         // W2-3: the new version, or link:<ID> with no record
		{"link_own", 422, "link.own", "link.title"},                           // a file this service itself serves (rest-api LINK_OWN_HOSTS)
		{"link_clip_unavailable", 422, "link.clip_unavailable", "link.title"}, // Э4: removed, restricted, sign-in
		{"link_clip_noformat", 422, "link.clip_noformat", "link.title"},
		{"link_clip_broken", 422, "link.clip_broken", "link.titleWait"}, // the engine, not the clip: later
		{"link_clip_none", 422, "link.clip_none", "link.title"},         // a post with no video to open (rest-api: Resolve unsupported, Probe none)
		{"link_clip_private", 422, "link.clip_private", "link.title"},   // a post of a private channel or group
		{"link_later", 422, "error.webpage_url", "link.title"},          // a later stage's code, with no text here
	} {
		pe := &api.PrivateError{Status: c.status, Code: c.code}
		if got := ClassifyError(errors.Wrap(pe, "failed to store resource by link")); got != c.key {
			t.Errorf("%s: key %s, want %s", c.code, got, c.key)
		}
		r := NewPrivateRefusal(pe, false, "")
		if r.Key != c.key || r.Title != c.title || r.SignIn || r.Upload {
			t.Errorf("%s: %+v", c.code, r)
		}
		if r.OwnFile != (c.code == "link_file" || c.code == "link_cloud") {
			t.Errorf("%s: OwnFile %v", c.code, r.OwnFile)
		}
		for _, k := range []string{c.key, c.title} {
			if _, ok := en[k]; !ok {
				t.Errorf("%s is not in locales/en.json", k)
			}
		}
	}
}
