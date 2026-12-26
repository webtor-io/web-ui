package i18n

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The Friends Pass term is a whole plural phrase per unit: every locale
// renders it with the count and the plan name, and Russian picks the
// accusative form the count asks for.
func TestGiftTermPhrasesRenderInEveryLocale(t *testing.T) {
	h := NewHelper(New(os.DirFS("../../locales")))
	for _, lang := range SupportedLangs {
		for _, p := range []string{"gift.announce", "gift.title", "gift.confirm", "profile.gift.intro", "profile.gift.trial"} {
			for _, c := range []struct {
				unit string
				n    int
			}{{"weeks", 1}, {"weeks", 2}, {"weeks", 5}, {"days", 1}, {"days", 3}, {"days", 10}} {
				out := h.Tn(lang, p+"."+c.unit, c.n, "Tier", "Gold")
				if strings.Contains(out, "{{") || strings.Contains(out, "<no value>") || !strings.Contains(out, "Gold") || !strings.Contains(out, strconv.Itoa(c.n)) {
					t.Errorf("%s %s.%s %d: %q", lang, p, c.unit, c.n, out)
				}
			}
		}
	}
	for _, c := range []struct {
		key  string
		n    int
		tier string
		want string
	}{
		{"gift.title.weeks", 1, "Gold", "Вам подарили 1 неделю Gold"},
		{"gift.title.weeks", 2, "Silver", "Вам подарили 2 недели Silver"},
		{"gift.title.days", 10, "Silver", "Вам подарили 10 дней Silver"},
	} {
		if got := h.Tn("ru", c.key, c.n, "Tier", c.tier); got != c.want {
			t.Errorf("%s %d: %q, want %q", c.key, c.n, got, c.want)
		}
	}
}

// U+00A0 after every number in the texts of isGiftText: the term never breaks.
// donate.patreon.trial is the main button of the "not new" refusal on /gift.
// A digit inside a name ("S3 and devices") is not a number.
func TestGiftTextsKeepNumbersWithTheirWords(t *testing.T) {
	split := regexp.MustCompile(`(\b\d+|\{\{\.(Count|GB|Size|Total|Rate)\}\}) \p{L}`)
	for lang, msgs := range localeFiles(t) {
		for k, v := range msgs {
			if (isGiftText(k) || k == "donate.patreon.trial") && split.MatchString(v) {
				t.Errorf("%s %s: %q", lang, k, v)
			}
		}
	}
}

func TestGiftTextsPutNoDotAfterADate(t *testing.T) {
	for lang, msgs := range localeFiles(t) {
		for k, v := range msgs {
			if isGiftText(k) && strings.Contains(v, "{{.Date}}.") {
				t.Errorf("%s %s: %q", lang, k, v)
			}
		}
	}
}

// Italian articles agree with what follows them, and nothing here knows the
// number or the day in advance: Intl writes a bare "8 gennaio", a sale may be
// 80% off. So a date shown by LocalTimeHTML follows "fino a:", never "fino
// al" (docs/i18n.md, Dates: "fino al 8" where Italian needs "fino all'8"),
// and a percent goes without an article ("Il 80%", "del 80%" are wrong).
func TestItalianPutsNoArticleBeforeANumber(t *testing.T) {
	article := regexp.MustCompile(`(?i)\b(il|al|del|dal|nel|sul) \{\{\.(Date|Until|Pct)\}\}`)
	for k, v := range localeFiles(t)["it"] {
		sale := strings.HasPrefix(k, "sale.") || strings.HasPrefix(k, "donate.sale.")
		if (isGiftText(k) || sale) && article.MatchString(v) {
			t.Errorf("%s: %q", k, v)
		}
	}
}

// Czech "s" turns into "se" before some words, and the plan's name is not known
// in advance ("s Silver" is wrong), so a noun stands between them. The texts
// about a trial copy, a film's try or one in Stremio say "ty", as most of the
// site does.
func TestCzechFitsAnyPlanAndSaysTy(t *testing.T) {
	bare, formal := regexp.MustCompile(`(?i)(^|\P{L})[sz] \{\{\.Tier\}\}`), regexp.MustCompile(`\p{L}+(íte|áte|[eě]te|[jrs]te)(\P{L}|$)`)
	for k, v := range localeFiles(t)["cs"] {
		if bare.MatchString(v) {
			t.Errorf("%s: %q", k, v)
		}
		if (strings.HasPrefix(k, "vault.reward.") || strings.HasPrefix(k, "vault.plan.") || strings.HasPrefix(k, "vault.start") || strings.HasPrefix(k, "action.noPeers.wait.") || strings.HasPrefix(k, "email.rewardEnding.") || strings.HasPrefix(k, "reward.film.") || strings.HasPrefix(k, "grace.plan.") || strings.HasPrefix(k, "stremio.try.") || strings.HasPrefix(k, "profile.stremio.try")) && formal.MatchString(v) {
			t.Errorf("%s: %q, want the informal address", k, v)
		}
	}
}

// isGiftText: the keys under the rules above — Friends Pass on the site and
// the letter before a gift ends, the trial copy, Vault's plan button and the
// no-seeders card that has them, the popup at the end of the free window, the
// title to try in Stremio.
func isGiftText(k string) bool {
	for _, p := range []string{"gift.", "profile.gift.", "email.passEnding.", "vault.reward.", "vault.plan.", "action.noPeers.wait.", "reward.film.", "grace.plan.", "stremio.try.", "profile.stremio.try"} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

// The texts about a trial copy, a film's try and one in Stremio, and the plan
// buttons beside them, name no plan, and only the plan's own trial says "free".
// The second half of a plan button, the term with "free" or the price with its
// period, does not break, the dash does not start a line, and the Turkish verb
// "devam et" ("continue") before it stays whole. A speed does not
// break after its slash: a button gives it no room. No number is written into a
// text.
func TestTrialWords(t *testing.T) {
	about := regexp.MustCompile(`^(vault\.plan\.|vault\.reward\.|email\.rewardEnding\.|action\.noPeers\.wait\.|reward\.film\.|grace\.plan\.|stremio\.try\.|profile\.stremio\.try|(vault\.startInBackground|email\.vaulted\.rewardUntil|email\.transfer_timeout\.rewardReturned)$)`)
	free := regexp.MustCompile(`(?i)бесплатн`)
	trial := regexp.MustCompile(`^((vault|grace)\.plan\.trial|stremio\.try\.(any|continue))$`)
	button := regexp.MustCompile(`^((vault|grace)\.plan\.(trial|price)|stremio\.try\.(any|continue|anyPrice|price))$`)
	tail := regexp.MustCompile(`— [^|]*`)
	for lang, msgs := range localeFiles(t) {
		for k, v := range msgs {
			if !about.MatchString(k) {
				continue
			}
			if strings.Contains(v, "{{.Tier}}") {
				t.Errorf("%s %s: names the plan: %q", lang, k, v)
			}
			if lang == "ru" && free.MatchString(v) != trial.MatchString(k) {
				t.Errorf("%s %s: %q", lang, k, v)
			}
			if strings.ContainsAny(v, "0123456789") {
				t.Errorf("%s %s: a number written into the text: %q", lang, k, v)
			}
			if strings.Contains(v, "Мбит/с") {
				t.Errorf("%s %s: no U+2060 after the slash: %q", lang, k, v)
			}
			if !button.MatchString(k) {
				continue
			}
			tails := tail.FindAllString(v, -1)
			if len(tails) == 0 {
				t.Errorf("%s %s: no second half: %q", lang, k, v)
			}
			if strings.Contains(v, " — ") {
				t.Errorf("%s %s: the dash may start a line: %q", lang, k, v)
			}
			if strings.Contains(v, "devam et") {
				t.Errorf("%s %s: the verb may break in two: %q", lang, k, v)
			}
			for _, s := range tails {
				if strings.Contains(strings.TrimPrefix(s, "— "), " ") {
					t.Errorf("%s %s: breaks: %q", lang, k, s)
				}
			}
		}
	}
}
