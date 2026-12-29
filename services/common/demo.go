package common

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
)

// DemoExamplesFlag is the "Try the demo" menu (DEMO_EXAMPLES): a JSON list of
// DemoExample. Empty, the demo is the DEMO_MAGNET torrent alone. The
// addresses live in the deployment values, never in the code.
const DemoExamplesFlag = "demo-examples"

// DemoFileFlag (DEMO_FILE) and DemoIMDBIDFlag (DEMO_IMDB_ID) are the file in
// DEMO_MAGNET's torrent and its film's IMDb id, for the embed examples that
// need them (handlers/embed/example); empty, those examples are off. The id is
// also what enrichment links the torrent to (DemoFilms).
const (
	DemoFileFlag   = "demo-file"
	DemoIMDBIDFlag = "demo-imdb-id"
)

// DemoFilms are the films the deployment says its demo is, IMDb id by resource
// id: DEMO_MAGNET's (DEMO_IMDB_ID) and the examples' (imdb).
func DemoFilms(c *cli.Context) map[string]string {
	films := map[string]string{}
	for _, e := range append(ParseDemoExamples(c.String(DemoExamplesFlag)),
		DemoExample{Kind: "torrent", URL: c.String(DemoMagnetFlag), IMDbID: c.String(DemoIMDBIDFlag)}) {
		if e.IMDbID == "" {
			continue
		}
		for _, id := range []string{e.infohash(), e.ID} {
			if id != "" {
				films[strings.ToLower(id)] = e.IMDbID
			}
		}
	}
	return films
}

// DemoExample is one item of the "Try the demo" menu, as DEMO_EXAMPLES lists it.
type DemoExample struct {
	Kind     string `json:"kind"`     // torrent | page | file | post
	URL      string `json:"url"`      // a magnet or infohash (torrent), an https address (the rest)
	Platform string `json:"platform"` // post: the platform's name in the platform list
	Hash     string `json:"hash"`     // page: the infohash of the torrent behind it (DemoOf)
	Credit   string `json:"credit"`   // optional, shown under the header of the item's page
	License  string `json:"license"`  // optional https address the credit links to
	// Title and Poster are what the menu row shows, and the item's page
	// instead of its own name and picture: the content's name, and a picture
	// served by this site (/pub/..., the deployment's public files).
	Title  string `json:"title"`
	Poster string `json:"poster"`
	// ID is the resource id of the item's page, for a link (file, post),
	// whose id is not in its address: DemoOf finds its page by it.
	ID string `json:"id"`
	// IMDbID is the item's film: enrichment links its page to it, whatever
	// the files are called (DemoFilms).
	IMDbID string `json:"imdb"`
	// Play is the path of the file the item starts playing; empty, the
	// page's own choice of file.
	Play  string `json:"play"`
	Label string `json:"-"` // a post's platform label, filled when shown
}

// PageHost is the host of a page item's address, without "www.", for the
// line under its page's title ("from a page on <host>"); "" for any other
// kind.
func (e DemoExample) PageHost() string {
	if e.Kind != "page" {
		return ""
	}
	u, err := url.Parse(e.URL)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}

var (
	demoPlatformRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	demoHashRe     = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	demoIMDbRe     = regexp.MustCompile(`^tt[0-9]{7,10}$`)
	demoPosterRe   = regexp.MustCompile(`^/pub/[a-z0-9_-]+(/[a-z0-9_-]+)*\.(jpg|png|webp)$`)
)

// ParseDemoExamples reads DEMO_EXAMPLES. An entry that does not hold is
// skipped with a warning naming its index and field, never a value.
func ParseDemoExamples(s string) []DemoExample {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var raws []json.RawMessage
	if json.Unmarshal([]byte(s), &raws) != nil { // the error would quote the list
		log.Warn("DEMO_EXAMPLES is not a JSON list")
		return nil
	}
	var out []DemoExample
	for i, raw := range raws {
		var e DemoExample
		field := "json"
		if json.Unmarshal(raw, &e) == nil {
			field = e.invalid()
		}
		if field != "" {
			log.WithField("index", i).WithField("field", field).Warn("demo example skipped")
			continue
		}
		out = append(out, e)
	}
	return out
}

// invalid names the field that does not hold, "" for none. A torrent is
// what the form reads as one; the rest are plain https addresses, the ones
// rest-api is given as they are, and a page carries its torrent's 40-hex
// infohash: without it the page's torrent would show ads.
func (e DemoExample) invalid() string {
	switch e.Kind {
	case "torrent":
		if _, _, err := ResolveQueryHash(e.URL); err != nil {
			return "url"
		}
	case "page", "file", "post":
		if !plainHTTPS(e.URL) {
			return "url"
		}
	default:
		return "kind"
	}
	switch {
	case e.Kind == "post" && !demoPlatformRe.MatchString(e.Platform):
		return "platform"
	case e.Kind == "page" && !demoHashRe.MatchString(e.Hash):
		return "hash"
	case !shortText(e.Credit):
		return "credit"
	case e.License != "" && !plainHTTPS(e.License):
		return "license"
	case !shortText(e.Title):
		return "title"
	case e.Poster != "" && !demoPosterRe.MatchString(e.Poster):
		return "poster"
	case e.ID != "" && !demoHashRe.MatchString(e.ID):
		return "id"
	case e.IMDbID != "" && !demoIMDbRe.MatchString(e.IMDbID):
		return "imdb"
	case e.Play != "" && !ValidPlayPath(e.Play):
		return "play"
	}
	return ""
}

// shortText is a line of the values shown as it is: 80 characters at most,
// nothing a template or markup would read.
func shortText(s string) bool {
	return utf8.RuneCountInString(s) <= 80 && !strings.ContainsAny(s, "<>{}")
}

// ValidPlayPath: a file's path inside a resource, as ?file= takes it: from
// the root, 512 bytes at most, no control characters.
func ValidPlayPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 512 {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func plainHTTPS(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// DemoExamples is DEMO_EXAMPLES, and says at start in one line what the menu
// holds: the kinds and the platforms' names, never an address.
func DemoExamples(c *cli.Context) []DemoExample {
	s := c.String(DemoExamplesFlag)
	// Without examples the button falls back to DEMO_MAGNET (web.Helper);
	// without that either there is no button, and the line says so.
	fallback := "the demo is DEMO_MAGNET"
	if c.String(DemoMagnetFlag) == "" {
		fallback = "DEMO_MAGNET is empty too: no demo button"
	}
	if strings.TrimSpace(s) == "" {
		log.Info("demo examples: off, DEMO_EXAMPLES is empty: " + fallback)
		return nil
	}
	ex := ParseDemoExamples(s)
	if len(ex) == 0 {
		log.Info("demo examples: off, no entry of DEMO_EXAMPLES holds: " + fallback)
		return nil
	}
	kinds := make([]string, len(ex))
	for i, e := range ex {
		kinds[i] = e.Kind
		if e.Kind == "post" {
			kinds[i] += " " + e.Platform
		}
	}
	log.Info("demo examples: " + strings.Join(kinds, ", "))
	return ex
}

// infohash is the torrent's of a torrent or page item, "" of a link.
func (e DemoExample) infohash() string {
	switch e.Kind {
	case "torrent":
		h, _, _ := ResolveQueryHash(e.URL)
		return h
	case "page":
		return e.Hash
	}
	return ""
}

// DemoOf is the example whose page the resource id is, nil for any other: a
// torrent item by its address's infohash, a page item by the hash the values
// give it, any item by its id (any case). By the id alone, for anyone:
// nothing a visitor posts makes a page a demo. A file or a post item is a
// link, whose page has no ads anyway; it is found by its id only.
func DemoOf(examples []DemoExample, id string) *DemoExample {
	if id == "" {
		return nil
	}
	for _, e := range examples {
		if strings.EqualFold(e.infohash(), id) || strings.EqualFold(e.ID, id) {
			return &e
		}
	}
	return nil
}
