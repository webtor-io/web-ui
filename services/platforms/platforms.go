// Package platforms is the site's view of the clip platform list: the file
// LINK_PLATFORMS_FILE names (key platforms.json of ConfigMap links), the one
// rest-api and the link resolver read. A platform the site names is a rule
// that is enabled, open at this instance's door and has a site entry; the
// names live in the deployment values, never in the code.
//
// The file is {"platforms":[rule, ...]}; of a rule the site reads
//
//	{"name":"example","enabled":true,"doors":[],
//	 "site":{"label":"Example","slug":"example-video-downloader","noun":""}}
//
// and ignores the rest. The noun, optional, says the platform's posts are a
// thing of their own (clips): its page then speaks of that. A rule with a bad name, label or slug, or a name
// taken by a rule before it, is skipped with its number and the field, never
// the value. The file is read again every Reload, so turning a platform off
// (enabled, doors, site) takes it off the site without a restart.
package platforms

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"

	"github.com/webtor-io/web-ui/services/common"
)

// FileFlag is the platform list file (LINK_PLATFORMS_FILE).
const FileFlag = "link-platforms-file"

// Reload is how often a List reads its file again.
const Reload = 30 * time.Second

// Site is a platform the site names: enabled in the clip platform list,
// open at this instance's door, with a label and a page slug. Noun, "" for
// most, is what its posts are when the shared copy's "videos from posts"
// would promise more than the platform gives ("clips": its page's copy is
// tool.platformClips over tool.platform, handlers/common AddPlatformPages).
// Hosts are the rule's hosts, as the resolver matches a post's address
// against them (ByHost).
type Site struct {
	Name, Label, Slug, Noun string
	Hosts                   []string
}

// List is the platform list file as the site sees it, read again every
// Reload.
type List struct {
	path, door string
	now        func() time.Time

	mu     sync.Mutex
	loaded bool
	at     time.Time
	sites  []Site // replaced, never changed
	read   bool   // text holds the file as last parsed
	text   string // to parse and log only when the file changed
}

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f, cli.StringFlag{
		Name:   FileFlag,
		Usage:  "the clip platform list rest-api reads (platforms.json); the site names its rules that are enabled, open at this door and have a site entry",
		EnvVar: "LINK_PLATFORMS_FILE",
	})
}

// New is the list the site names platforms from: nil with LINKS off (the
// form takes no links) or no file. It says so at start, in one line.
func New(c *cli.Context) *List {
	if !c.Bool(common.LinksFlag) {
		log.Info("platforms on the site: off, LINKS is not set")
		return nil
	}
	path := c.String(FileFlag)
	if path == "" {
		log.Info("platforms on the site: off, LINK_PLATFORMS_FILE is not set")
		return nil
	}
	door := ""
	if u, err := url.Parse(c.String(common.DomainFlag)); err == nil {
		door = u.Hostname()
	}
	l := NewList(path, door, nil)
	log.Infof("platforms on the site: %s (%s, re-read every %v)", names(l.current()), path, Reload)
	return l
}

// NewList reads path lazily for door; "" is nil, which names no platform.
// now nil is time.Now.
func NewList(path, door string, now func() time.Time) *List {
	if path == "" {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &List{path: path, door: door, now: now}
}

// Sites is a copy of the platforms the site names now, in file order.
func (l *List) Sites() []Site { return slices.Clone(l.current()) }

// Site is the platform of that name, while the site names it.
func (l *List) Site(name string) (Site, bool) {
	for _, s := range l.current() {
		if s.Name == name {
			return s, true
		}
	}
	return Site{}, false
}

// ByHost is the platform whose hosts take host (one of them, or a subdomain
// of one: www.example.org is example.org's), while the site names it.
func (l *List) ByHost(host string) (Site, bool) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, s := range l.current() {
		for _, h := range s.Hosts {
			if h = strings.ToLower(h); host == h || strings.HasSuffix(host, "."+h) {
				return s, true
			}
		}
	}
	return Site{}, false
}

// On: does the site name the platform now.
func (l *List) On(name string) bool {
	_, ok := l.Site(name)
	return ok
}

func (l *List) current() []Site {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if now := l.now(); !l.loaded || now.Sub(l.at) >= Reload {
		// The first read is said by New's start line.
		first, before := !l.loaded, names(l.sites)
		l.loaded, l.at = true, now
		l.load()
		if after := names(l.sites); !first && after != before {
			log.Info("platforms on the site: " + after)
		}
	}
	return l.sites
}

// load reads the file, as the resolver does: a missing file is an empty
// list; a read error or a file that does not parse keeps the list read
// before and says so on every read.
func (l *List) load() {
	b, err := os.ReadFile(l.path)
	if errors.Is(err, fs.ErrNotExist) {
		l.read, l.sites = false, nil
		return
	}
	if err != nil {
		log.WithError(err).Warn("failed to read link platforms, keeping the list read before")
		return
	}
	if l.read && string(b) == l.text {
		return
	}
	var top struct {
		Platforms []json.RawMessage `json:"platforms"`
	}
	if json.Unmarshal(b, &top) != nil { // the error would quote the file
		log.Warn("failed to parse link platforms, keeping the list read before")
		return
	}
	l.read, l.text = true, string(b)
	l.sites = sites(top.Platforms, l.door)
}

var (
	nameRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	labelRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} .&+()-]{0,31}$`)
	// The slug is a gin route registered at start: a fixed suffix keeps it
	// off every route the site has (login, about), whose second
	// registration panics, a crash loop out of the values.
	slugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*-downloader$`)
	// The noun names a key prefix (tool.platform<Noun>): one word.
	nounRe = regexp.MustCompile(`^[a-z]{1,16}$`)
)

type rule struct {
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Doors   []string `json:"doors"`
	Hosts   []string `json:"hosts"`
	Site    *struct {
		Label string `json:"label"`
		Slug  string `json:"slug"`
		Noun  string `json:"noun"`
	} `json:"site"`
}

// sites are the rules the site names at door. A rule off or without a site
// entry is left out silently.
func sites(raws []json.RawMessage, door string) []Site {
	var out []Site
	names, slugs := map[string]bool{}, map[string]bool{}
	for i, raw := range raws {
		var r rule
		if json.Unmarshal(raw, &r) != nil {
			skipped(i, "json")
			continue
		}
		first := !names[r.Name]
		names[r.Name] = true
		if !r.Enabled || r.Site == nil {
			continue
		}
		field := ""
		switch {
		case !first || !nameRe.MatchString(r.Name):
			field = "name"
		case !labelRe.MatchString(r.Site.Label):
			field = "label"
		case len(r.Site.Slug) > 64 || !slugRe.MatchString(r.Site.Slug) || slugs[r.Site.Slug]:
			field = "slug"
		case r.Site.Noun != "" && !nounRe.MatchString(r.Site.Noun):
			field = "noun"
		}
		if field != "" {
			skipped(i, field)
			continue
		}
		if len(r.Doors) > 0 && !slices.ContainsFunc(r.Doors, func(d string) bool { return strings.EqualFold(d, door) }) {
			continue
		}
		slugs[r.Site.Slug] = true
		out = append(out, Site{Name: r.Name, Label: r.Site.Label, Slug: r.Site.Slug, Noun: r.Site.Noun, Hosts: r.Hosts})
	}
	return out
}

func skipped(rule int, field string) {
	log.WithField("rule", rule).WithField("field", field).Warn("platform site skipped")
}

func names(s []Site) string {
	if len(s) == 0 {
		return "none"
	}
	n := make([]string, len(s))
	for i, p := range s {
		n[i] = p.Name
	}
	return strings.Join(n, ", ")
}
