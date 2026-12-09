package i18n

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pkg/errors"
	log "github.com/sirupsen/logrus"
	"golang.org/x/text/language"
)

// SupportedLangs is the list of locales the app supports, in language-switcher
// display order (EN first, then alphabetical by code).
//
// Populated by New() from the locale FS — adding a `xx.json` file under
// `locales/` is enough for both server and the language switcher to pick
// it up. Stays empty until New() runs; consumers that need it before that
// (notably tests in other packages) should call New() in TestMain.
var SupportedLangs []string

// DefaultLang is the canonical English code. Used for "no URL prefix" and
// fallback cases throughout the i18n stack.
var DefaultLang = "en"

// LangPath prefixes a path with the language code if it isn't the default.
// Mirrors the template helper `langPath` (services/web/helper.go) so handlers
// can build lang-aware redirect targets without going through templates.
// Empty or default lang returns the path unchanged.
func LangPath(lang, path string) string {
	if lang == "" || lang == DefaultLang {
		return path
	}
	return "/" + lang + path
}

// LangNames maps a 2-letter locale code to its native display name. This is
// the one piece of per-locale metadata that cannot be derived from the
// filesystem — when adding a new locale, add an entry here too. New() will
// fail loudly at startup if a locale file has no LangNames entry.
//
// Note: "pt" carries Brazilian Portuguese (PT-BR) content. We use the bare
// two-letter code for URL/middleware simplicity — see middleware.go which
// assumes 2-char prefixes. If/when we add European Portuguese, split this
// into "pt-br" and "pt-pt" and teach the middleware about variable-length
// prefixes.
var LangNames = map[string]string{
	"en": "English",
	"ru": "Русский",
	"es": "Español",
	"de": "Deutsch",
	"fr": "Français",
	"pt": "Português",
	"it": "Italiano",
	"pl": "Polski",
	"tr": "Türkçe",
	"nl": "Nederlands",
	"cs": "Čeština",
	"zh": "简体中文",
}

type Service struct {
	Bundle *i18n.Bundle
	// keys are DefaultLang's IDs, sorted: what Derive copies from.
	keys []string
}

var globalService *Service

// GlobalService returns the singleton Service instance created by New().
// Panics if called before New().
func GlobalService() *Service {
	if globalService == nil {
		panic("i18n: GlobalService() called before New()")
	}
	return globalService
}

// New scans localeFS for `xx.json` files (2-letter codes only), populates
// the package-level SupportedLangs, and loads each one into the i18n bundle.
// Calling New is the single point that wires the supported-locales list at
// runtime; consumers that read SupportedLangs do so AFTER New runs.
//
// Panics on programming errors (locale file present but missing LangNames
// entry) — these would otherwise produce confusing UI gaps that are hard
// to track down post-deploy.
func New(localeFS fs.FS) *Service {
	SupportedLangs = discoverLocales(localeFS)

	bundle := i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("json", unmarshalStrippingAtKeys)
	for _, lang := range SupportedLangs {
		_, err := bundle.LoadMessageFileFS(localeFS, lang+".json")
		if err != nil {
			log.WithError(err).WithField("lang", lang).Error("failed to load locale file")
		}
	}
	svc := &Service{Bundle: bundle, keys: defaultKeys(localeFS)}
	globalService = svc
	return svc
}

// defaultKeys lists DefaultLang's keys, sorted. The "@" notes stay in: one is
// never under a prefix without "@", and under one it is not in the bundle, so
// Derive refuses it as a text that does not render. A file that does not read
// gives none; the load above has logged it.
func defaultKeys(localeFS fs.FS) []string {
	data, err := fs.ReadFile(localeFS, DefaultLang+".json")
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(m))
}

// Derive adds, in every language of the bundle, a message to+suffix for each
// DefaultLang key from+suffix, rendered with data: one page's keys out of a
// copy written once (handlers/common AddPlatformPages), so templates and key
// checks take that page as any other. A language without the key gets the
// English text, as T would show.
//
// It refuses, adding nothing, when no key is under from, or a text does not
// render, keeps "{{" or says "<no value>" (data lacks a field).
//
// Startup only, before any request: go-i18n's Bundle is not safe to add to
// while Localizers read it.
func (s *Service) Derive(from, to string, data map[string]any) error {
	type derived struct {
		tag  language.Tag
		msgs []*i18n.Message
	}
	var all []derived
	for _, tag := range s.Bundle.LanguageTags() {
		loc := s.Localizer(tag.String())
		d := derived{tag: tag}
		for _, k := range s.keys {
			if !strings.HasPrefix(k, from+".") {
				continue
			}
			id := to + k[len(from):]
			text := TranslateWithLocalizerData(loc, k, data)
			switch {
			case text == k:
				return errors.Errorf("derive %s (%s): the template does not render", id, tag)
			case strings.Contains(text, "<no value>"):
				return errors.Errorf("derive %s (%s): <no value> in the text, the data lacks a field", id, tag)
			case strings.Contains(text, "{{"):
				return errors.Errorf("derive %s (%s): {{ left in the text", id, tag)
			}
			d.msgs = append(d.msgs, &i18n.Message{ID: id, Other: text})
		}
		if len(d.msgs) == 0 {
			return errors.Errorf("derive %s: no key under %s", to, from)
		}
		all = append(all, d)
	}
	for _, d := range all {
		if err := s.Bundle.AddMessages(d.tag, d.msgs...); err != nil {
			return errors.Wrapf(err, "derive %s (%s)", to, d.tag)
		}
	}
	return nil
}

// discoverLocales lists files in the root of localeFS, keeps only 2-letter
// `xx.json` names, validates each has a LangNames entry, and returns codes
// in switcher display order: DefaultLang first, then the rest sorted
// alphabetically.
func discoverLocales(localeFS fs.FS) []string {
	entries, err := fs.ReadDir(localeFS, ".")
	if err != nil {
		log.WithError(err).Error("failed to read locales directory")
		return nil
	}
	var codes []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		code := strings.TrimSuffix(name, ".json")
		// Restrict to 2-letter codes — guards against backups (en.json.bak),
		// drafts named in full (`portuguese.json`), or future variant codes
		// that the URL middleware doesn't yet support.
		if len(code) != 2 {
			log.WithField("file", name).Warn("ignoring non-2-letter locale file")
			continue
		}
		if _, ok := LangNames[code]; !ok {
			panic(fmt.Sprintf(
				"i18n: locales/%s.json has no entry in LangNames map "+
					"(services/i18n/i18n.go) — add the native display name "+
					"alongside the translation file",
				code))
		}
		codes = append(codes, code)
	}
	sort.Strings(codes)

	// EN first, others alphabetical — matches historical switcher order
	// where the default language leads the dropdown.
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		if c == DefaultLang {
			out = append(out, c)
			break
		}
	}
	for _, c := range codes {
		if c != DefaultLang {
			out = append(out, c)
		}
	}
	return out
}

// unmarshalStrippingAtKeys decodes a locale JSON file and removes any keys
// whose names start with "@". Those keys carry translator context (ARB-style
// metadata, e.g. "@support.work": "Title of the copyrighted creative work…")
// and must not be registered as translatable messages with the i18n bundle.
//
// go-i18n's loader (ParseMessageFileBytes) passes v as *interface{}; after
// json.Unmarshal the underlying value is a map[string]interface{} for a JSON
// object locale file. We mutate that map in place to drop "@" keys.
func unmarshalStrippingAtKeys(data []byte, v any) error {
	if err := json.Unmarshal(data, v); err != nil {
		return err
	}
	ptr, ok := v.(*interface{})
	if !ok {
		return nil
	}
	m, ok := (*ptr).(map[string]interface{})
	if !ok {
		return nil
	}
	for k := range m {
		if strings.HasPrefix(k, "@") {
			delete(m, k)
		}
	}
	return nil
}

func (s *Service) Localizer(lang string) *i18n.Localizer {
	return i18n.NewLocalizer(s.Bundle, lang)
}

// IsSupported reports whether the given lang code is in SupportedLangs.
// Returns false if New has not yet been called (SupportedLangs is empty).
func IsSupported(lang string) bool {
	for _, l := range SupportedLangs {
		if l == lang {
			return true
		}
	}
	return false
}
