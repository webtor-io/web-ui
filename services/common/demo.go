package common

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
)

// DemoExamplesFlag is the "Try the demo" menu (DEMO_EXAMPLES): a JSON list of
// DemoExample. Empty, the demo is the DEMO_MAGNET torrent alone. The
// addresses live in the deployment values, never in the code.
const DemoExamplesFlag = "demo-examples"

// DemoExample is one item of the "Try the demo" menu, as DEMO_EXAMPLES lists it.
type DemoExample struct {
	Kind     string `json:"kind"`     // torrent | page | file | post
	URL      string `json:"url"`      // a magnet or infohash (torrent), an https address (the rest)
	Platform string `json:"platform"` // post: the platform's name in the platform list
	Credit   string `json:"credit"`   // optional, shown as is under the item
	License  string `json:"license"`  // optional https address the credit links to
	Label    string `json:"-"`        // a post's platform label, filled when shown
}

var demoPlatformRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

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
// rest-api is given as they are.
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
	case utf8.RuneCountInString(e.Credit) > 80 || strings.ContainsAny(e.Credit, "<>{}"):
		return "credit"
	case e.License != "" && !plainHTTPS(e.License):
		return "license"
	}
	return ""
}

func plainHTTPS(s string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// DemoExamples is DEMO_EXAMPLES, and says at start in one line what the menu
// holds: the kinds and the platforms' names, never an address.
func DemoExamples(c *cli.Context) []DemoExample {
	s := c.String(DemoExamplesFlag)
	if strings.TrimSpace(s) == "" {
		log.Info("demo examples: off, DEMO_EXAMPLES is empty: the demo is DEMO_MAGNET")
		return nil
	}
	ex := ParseDemoExamples(s)
	if len(ex) == 0 {
		log.Info("demo examples: off, no entry of DEMO_EXAMPLES holds: the demo is DEMO_MAGNET")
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

// Key names the example in its load's demo token and in the session
// (handlers/session, the demo add): 16 hex of the SHA-256 of its address.
// Not the address itself: the session is a 4 KB cookie.
func (e DemoExample) Key() string {
	sum := sha256.Sum256([]byte(e.URL))
	return hex.EncodeToString(sum[:8])
}

// DemoByURL is the example whose address the form posted, nil for any other
// query: the address exactly as the menu sends it, spaces around trimmed.
func DemoByURL(examples []DemoExample, query string) *DemoExample {
	q := strings.TrimSpace(query)
	for _, e := range examples {
		if e.URL == q {
			return &e
		}
	}
	return nil
}

// DemoOf is the example the resource id is, nil for any other resource: an
// example whose address is the id's torrent (a torrent example, by its
// infohash), or one whose load signed the id for this session (keys:
// handlers/session DemoKeys). Nothing else makes a resource a demo, so no
// address a visitor chooses gets its page without ads.
func DemoOf(examples []DemoExample, id string, keys []string) *DemoExample {
	for _, e := range examples {
		if h, _, err := ResolveQueryHash(e.URL); slices.Contains(keys, e.Key()) || (err == nil && strings.EqualFold(h, id)) {
			return &e
		}
	}
	return nil
}
