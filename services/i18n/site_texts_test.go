package i18n

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// platformFields are the keys under tool.platform, the copy of every platform
// page (handlers/common PlatformKeys), derived per platform at startup.
var platformFields = []string{"title", "benefit", "description",
	"about.steps.title", "about.steps.subtitle",
	"about.steps.step1.title", "about.steps.step1.text",
	"about.steps.step2.title", "about.steps.step2.text",
	"about.steps.step3.title", "about.steps.step3.text",
	"about.explained.title", "about.explained.p1", "about.explained.p2",
	"about.benefits.title", "about.benefits.subtitle",
	"about.benefits.item1", "about.benefits.item2", "about.benefits.item3", "about.benefits.item4"}

// siteKeys: the texts that say what the site opens and name the platforms of
// the platform list (LINK_PLATFORMS_FILE), the platform pages among them.
// Names come only through placeholders: none is written into a locale.
var siteKeys = append([]string{"home.placeholder_posts", "home.accepts", "home.acceptsPosts", "home.listSeparator",
	"home.demo.torrent", "home.demo.page", "home.demo.file", "home.demo.post", "about.cta.post", "about.ownContent"},
	prefixed("tool.platform.", platformFields)...)

func prefixed(p string, keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = p + k
	}
	return out
}

var placeholder = regexp.MustCompile(`{{\.\w+}}`)

// Every site text in every locale, with the placeholders of the English one,
// and none says Webtor searches or finds (it is a player, not a search
// engine) or, in Russian, "стримьте" (docs/i18n.md).
func TestSiteTextsInEveryLocale(t *testing.T) {
	locales := localeFiles(t)
	if len(locales) != 12 {
		t.Fatalf("%d locales, want 12", len(locales))
	}
	holes := func(v string) []string {
		h := placeholder.FindAllString(v, -1)
		slices.Sort(h)
		return h
	}
	bans := map[string]*regexp.Regexp{
		"en": regexp.MustCompile(`(?i)\b(find|finds|search|searches)\b`),
		"ru": regexp.MustCompile(`(?i)(ищ|найд|поиск|стрим)`),
	}
	en := locales[DefaultLang]
	for lang, msgs := range locales {
		for _, k := range siteKeys {
			v := msgs[k]
			if v == "" {
				t.Errorf("%s: %s = %q", lang, k, v)
				continue
			}
			if got, want := holes(v), holes(en[k]); !slices.Equal(got, want) {
				t.Errorf("%s: %s has placeholders %v, en has %v: %q", lang, k, got, want, v)
			}
			if re := bans[lang]; re != nil && re.MatchString(v) {
				t.Errorf("%s: %s says %q: %q", lang, k, re.FindString(v), v)
			}
		}
	}
}

// words splits s into lower-case words, punctuation dropped.
func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}

// A platform page's copy, derived for a platform labelled Example, in every
// language: the name is in the title, the benefit and the description, every
// text renders, and the <title> ("Title – Benefit") does not say one thing
// twice: the benefit, the page's H1 as well, does not open with the title's
// first word, and no three words come twice.
func TestPlatformPageCopy(t *testing.T) {
	oldLangs, oldGlobal := SupportedLangs, globalService
	t.Cleanup(func() { SupportedLangs, globalService = oldLangs, oldGlobal })
	svc := New(os.DirFS("../../locales"))
	const to = "tool.exampleVideoDownloader"
	if err := svc.Derive("tool.platform", to, map[string]any{"Platform": "Example"}); err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if len(SupportedLangs) != 12 {
		t.Fatalf("%d languages, want 12", len(SupportedLangs))
	}
	h := NewHelper(svc)
	for _, lang := range SupportedLangs {
		get := func(f string) string { return h.T(lang, to+"."+f) }
		for _, f := range []string{"title", "benefit", "description"} {
			if !strings.Contains(get(f), "Example") {
				t.Errorf("%s: %s lacks Example: %q", lang, f, get(f))
			}
		}
		for _, f := range platformFields {
			if v := get(f); v == to+"."+f || strings.Contains(v, "{{") || strings.Contains(v, "<no value>") {
				t.Errorf("%s: %s did not render: %q", lang, f, v)
			}
		}
		title, benefit := get("title"), get("benefit")
		if tw, bw := words(title), words(benefit); len(tw) > 0 && len(bw) > 0 && tw[0] == bw[0] {
			t.Errorf("%s: benefit starts as title: %q – %q", lang, title, benefit)
		}
		w := words(title + " – " + benefit)
		seen := map[string]bool{}
		for i := 0; i+3 <= len(w); i++ {
			p := strings.Join(w[i:i+3], " ")
			if seen[p] {
				t.Errorf("%s: %q twice in %q – %q", lang, p, title, benefit)
			}
			seen[p] = true
		}
	}
}

// ownContentLink is the footer line's link to the terms' clause, the same in
// every locale but for the word "Terms".
// (zh with its full-width brackets and comma).
var ownContentLink = regexp.MustCompile(`[(（]<a href='\{\{\.TermsURL\}\}' class='underline hover:text-w-text'>[^<]+[,，] ?§12\.6</a>[)）]`)

var tag = regexp.MustCompile(`<[^>]+>`)

// The platform pages and the home line say the site is a tool for one's own
// content in the owner's words (2026-12-09), en and ru as written; and every
// locale's footer line links the terms' §12.6 -- the number the terms carry.
func TestOwnContentCopy(t *testing.T) {
	locales := localeFiles(t)
	owner := map[string]map[string]string{
		"en": {
			"home.acceptsPosts":         "Magnet links, .torrent files, torrent pages, video files and your posts on {{.Platforms}} — watch and download.",
			"tool.platform.title":       "{{.Platform}} Video Downloader",
			"tool.platform.benefit":     "Save Your Own Videos from {{.Platform}} Posts",
			"tool.platform.description": "Paste a link to your public {{.Platform}} post: watch the video right in the browser or download the file. Nothing to install, no {{.Platform}} account needed.",
		},
		"ru": {
			"home.acceptsPosts":         "Магнет-ссылки, .torrent-файлы, страницы раздач, видеофайлы и ваши посты в {{.Platforms}} — смотрите и скачивайте.",
			"tool.platform.title":       "Скачать видео из {{.Platform}}",
			"tool.platform.benefit":     "Сохраните свои ролики из постов в {{.Platform}}",
			"tool.platform.description": "Вставьте ссылку на свой публичный пост в {{.Platform}} — ролик откроется прямо в браузере, его можно посмотреть или скачать. Ничего не нужно устанавливать, аккаунт в {{.Platform}} не нужен.",
		},
	}
	for lang, want := range owner {
		for k, v := range want {
			if got := locales[lang][k]; got != v {
				t.Errorf("%s: %s = %q, the owner's words are %q", lang, k, got, v)
			}
		}
	}
	lines := map[string]string{
		"en": "Only for your own content or content you have permission to save (Terms, §12.6).",
		"ru": "Только для своего контента или того, на который у вас есть разрешение (Условия, §12.6).",
	}
	for lang, msgs := range locales {
		v := msgs["about.ownContent"]
		if !ownContentLink.MatchString(v) {
			t.Errorf("%s: about.ownContent does not link §12.6: %q", lang, v)
			continue
		}
		if want, ok := lines[lang]; ok {
			if got := tag.ReplaceAllString(v, ""); got != want {
				t.Errorf("%s: about.ownContent reads %q, the owner's words are %q", lang, got, want)
			}
		}
	}
}
