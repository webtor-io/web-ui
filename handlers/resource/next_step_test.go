package resource

import (
	"html"
	"html/template"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	proto "github.com/webtor-io/claims-provider/proto"
	ra "github.com/webtor-io/rest-api/services"
	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/offer/offertest"
	"github.com/webtor-io/web-ui/services/onboarding"
	"github.com/webtor-io/web-ui/services/payments"
)

// The card a download opens (partials/next_step/download.html): the server
// renders it hidden, for its script to show. The control group gets an
// empty marker in its place.
func TestAfterDownloadCard(t *testing.T) {
	tpl := resourceTemplates(t)
	funcs := intentFuncs(t)
	tr := funcs["t"].(func(string, string) string)
	text := func(key string) string { return template.HTMLEscapeString(tr("ru", key)) }

	member := signedIn
	guest := &auth.User{}
	stremio := onboarding.Step{Key: onboarding.StepStremio, TitleKey: "onboarding.stremio.title",
		DescKey: "onboarding.stremio.desc", CTAKey: "onboarding.stremio.cta", Path: "/profile", Fragment: "#stremio"}
	save := onboarding.Step{Key: onboarding.StepSave}

	render := func(u *auth.User, arm string, main *onboarding.Step, quiet ...onboarding.Step) (page, card string) {
		gd := intentPage("", false)
		gd.NextDownload = onboarding.NextSteps{Main: main, Quiet: quiet}
		ctx := pageContext("ru", gd)
		ctx.User, ctx.Arm, ctx.Path = u, arm, "/"+intentHash
		return execute(t, tpl, "main", ctx), execute(t, tpl, "next_step/download", ctx)
	}
	// placed: above the file card and the list.
	placed := func(name, page string) {
		t.Helper()
		i, content := strings.Index(page, `id="next-step-download"`), strings.Index(page, `id="content"`)
		if i < 0 || content < 0 || i > content {
			t.Errorf("%s: card at %d, #content at %d", name, i, content)
		}
	}
	tag := func(name, card, pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindString(card)
		if m == "" {
			t.Fatalf("%s: no %s:\n%s", name, pattern, card)
		}
		return m
	}
	has := func(name, s string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("%s: no %q:\n%s", name, w, s)
			}
		}
	}
	hasNot := func(name, s string, want ...string) {
		t.Helper()
		for _, w := range want {
			if strings.Contains(s, w) {
				t.Errorf("%s: has %q:\n%s", name, w, s)
			}
		}
	}
	// treatment holds for every card shown: hidden until the script, no
	// display class to beat the attribute, events that name their step.
	treatment := func(name, page, card, mainKey string, actions ...string) {
		t.Helper()
		placed(name, page)
		root := tag(name, card, `<div id="next-step-download"[^>]*>`)
		has(name, root, ` hidden>`, `class="offer-card `, `data-hint="next-step"`, `data-dismiss-key="next-step-download-`+mainKey+`-dismissed"`)
		if regexp.MustCompile(`[" ](flex|grid|block)[" ]`).MatchString(root) {
			t.Errorf("%s: a display class beats hidden: %s", name, root)
		}
		if first := regexp.MustCompile(`data-step="([^"]*)"`).FindStringSubmatch(card); first == nil || first[1] != mainKey {
			t.Errorf("%s: the first step is %v, want %s", name, first, mainKey)
		}
		for _, block := range regexp.MustCompile(`<div data-step=[^>]*>`).FindAllString(card, -1) {
			step := regexp.MustCompile(`data-step="([^"]*)"`).FindStringSubmatch(block)[1]
			if step == "bye" { // the last word, not a step to count
				continue
			}
			has(name, block, `data-umami-impression="next-step-shown"`, `data-umami-impression-step="`+step+`"`,
				`data-umami-impression-surface="download"`, `data-umami-impression-arm="treatment"`, `data-impression-scope="visit"`)
			hasNot(name, block, `class=`)
		}
		// Each step is one frame that opens with its icon and title.
		for _, step := range strings.Split(card, "<div data-step=")[1:] {
			if strings.Count(step, `class="offer-card-in"`) != 1 || !regexp.MustCompile(`<div class="offer-card-in">\s*<svg [^>]*>(\s*<[a-z]+ [^>]*>)+\s*</svg>\s*<h2>[^<]+</h2>`).MatchString(step) {
				t.Errorf("%s: not one frame with an icon and a title:\n<div data-step=%s", name, step)
			}
			// Its action stands in the frame's own place for it, on which the
			// button's width and place hang; a question and a goodbye have none.
			acts := 1
			if strings.HasPrefix(step, `"where"`) || strings.HasPrefix(step, `"bye"`) {
				acts = 0
			}
			if got := strings.Count(step, `class="offer-card-act"`); got != acts {
				t.Errorf("%s: %d places for the action, want %d:\n<div data-step=%s", name, got, acts, step)
			}
		}
		var got []string
		for _, el := range regexp.MustCompile(`<(a|button) [^>]*>`).FindAllString(card, -1) {
			if strings.Contains(el, "data-umami-event=") {
				has(name, el, `data-umami-event="next-step-click"`, `data-umami-event-step="`,
					`data-umami-event-surface="download"`, `data-umami-event-arm="treatment"`)
				got = append(got, regexp.MustCompile(`data-umami-event-action="([^"]*)"`).FindStringSubmatch(el)[1])
			} else {
				t.Errorf("%s: no event on %s", name, el)
			}
		}
		if !slices.Equal(got, actions) {
			t.Errorf("%s: actions %v, want %v", name, got, actions)
		}
		hasNot(name, card, text("onboarding.whatsNext"))
		// The live region: empty, and before the card, whose hidden would hide it.
		said, _, _ := strings.Cut(card, `<div id="next-step-download"`)
		has(name, said, `<p class="sr-only" role="status" data-next-step-announce></p>`)
	}
	page, card := render(guest, nextstep.ArmTreatment, &save)
	treatment("guest save", page, card, "save", "save", "not-now")
	has("guest save", card, text("nextStep.download.title"), text("nextStep.download.text"))
	hasNot("guest save", card, "<form", "/lib/add", `data-step="sign-in"`)
	savesAtSignIn(t, "guest save", card)

	page, card = render(member, nextstep.ArmTreatment, &save, stremio)
	treatment("member save", page, card, "save", "save", "not-now", "open")
	has("member save", card, `<form class="offer-card-act"`, `action="/ru/lib/add"`, `data-async-target="#library-button"`, `value="`+intentHash+`"`,
		text("nextStep.download.title"), text("nextStep.download.text"),
		// What the script says of a save that failed.
		`data-failed="`+text("error.generic")+`"`)
	hasNot("member save", card, "_csrf", "/login", "data-save-at-sign-in")
	quiet := tag("member save", card, `<a [^>]*href="/ru/profile#stremio"[^>]*>[^<]*</a>`)
	has("member save: quiet", quiet, "Смотрите на ТВ через Stremio", `data-umami-event-step="stremio"`, `data-umami-event-action="open"`)
	hasNot("member save: quiet", quiet, "data-async-target")

	page, card = render(member, nextstep.ArmTreatment, &stremio)
	treatment("member stremio", page, card, "stremio", "open", "not-now")
	has("member stremio", card, text("onboarding.stremio.title"), text("onboarding.stremio.desc"), "Настроить Stremio", `href="/ru/profile#stremio"`)
	hasNot("member stremio", card, "/lib/add", "/login", "data-async-target")

	// The control group: the same data, the same step counted, nothing drawn.
	page, card = render(guest, nextstep.ArmControl, &save)
	placed("control", page)
	has("control", tag("control", card, `<div id="next-step-download"[^>]*>`), ` hidden`)
	has("control", card, `data-step="save"`, `data-umami-impression="next-step-shown"`, `data-umami-impression-step="save"`,
		`data-umami-impression-surface="download"`, `data-umami-impression-arm="control"`, `data-impression-scope="visit"`)
	hasNot("control", card, "data-hint", "data-dismiss-key", "/lib/add", "data-umami-event", "<a ", "<button", "<form", "<p",
		text("nextStep.download.title"), text("onboarding.whatsNext"))

	page, card = render(member, nextstep.ArmTreatment, nil)
	if strings.TrimSpace(card) != "" {
		t.Errorf("no step, a card:\n%s", card)
	}
	hasNot("no step", page, `id="next-step-download"`)

	// The watch step comes before the main one, with or without a speed, and
	// makes a card of its own where there is no main step.
	tier := &proto.Tier{}
	watch := func(u *auth.User, arm string, main *onboarding.Step, mbps int) (page, card string) {
		gd := intentPage("", false)
		gd.NextDownload, gd.Watch = onboarding.NextSteps{Main: main}, &WatchOffer{Mbps: mbps}
		ctx := pageContext("ru", gd)
		ctx.Claims = &claims.Data{Context: &proto.Context{Tier: tier}, Claims: &proto.Claims{Site: &proto.Site{}}}
		ctx.User, ctx.Arm, ctx.Path = u, arm, "/"+intentHash
		return execute(t, tpl, "main", ctx), execute(t, tpl, "next_step/download", ctx)
	}
	page, card = watch(guest, nextstep.ArmTreatment, &save, 50)
	placed("watch", page)
	has("watch", tag("watch", card, `<div id="next-step-download"[^>]*>`), ` hidden>`, `data-dismiss-key="next-step-download-save-dismissed"`)
	first := tag("watch", card, `<div data-step=[^>]*>`)
	has("watch", first, `data-step="watch"`, `data-dismiss-key="next-step-download-watch-dismissed"`, `data-umami-impression-step="watch"`)
	has("watch", card, text("nextStep.download.watchTitle"), "до\u00a050\u00a0Мбит/", `data-next-step-watch`, `data-umami-event-action="watch"`,
		`data-step="save"`)
	hasNot("watch", card, text("nextStep.download.watchTextPlain"))
	// What its script looks for on the page (lib/nextStep.js watchButton).
	has("watch: the file card", page, `id="download-modal-item-mp4"`, `id="form-stream-item-mp4" action="/ru/stream-video"`, `id="log-item-mp4"`)

	page, card = watch(member, nextstep.ArmTreatment, nil, 0)
	// "Later" leads to the question, and "On a TV" away from the card.
	treatment("watch alone", page, card, "watch", "watch", "not-now", "tv", "device", "here", "own", "not-now")
	has("watch alone", card, text("nextStep.download.watchTextPlain"), text("nextStep.where.later"), text("nextStep.where.title"),
		text("nextStep.where.tv"), text("nextStep.where.device"), text("nextStep.where.here"), text("nextStep.where.own"), text("nextStep.where.bye"))
	hasNot("watch alone", card, "Мбит", `data-step="save"`, `data-step="tv"`)
	steps := func(card string) (keys []string) {
		for _, m := range regexp.MustCompile(`data-step="([^"]*)"([^>]*)>`).FindAllStringSubmatch(card, -1) {
			if keys = append(keys, m[1]); slices.Contains([]string{"where", "bye"}, m[1]) {
				has("later: "+m[1], m[2], ` hidden`, `data-dismiss-key="next-step-download-`+m[1]+`-dismissed"`)
			}
		}
		return
	}
	// "On a TV" is a link to connecting the addon, for whoever has that ahead or
	// has no plan: a guest signs in on the way, and lands where a member does.
	// Whoever pays and has the addon answers with a button, and is offered the
	// save. It looks like the answers next to it either way.
	for _, c := range []struct {
		name string
		u    *auth.User
		main *onboarding.Step
		tier uint32
		link bool
	}{
		{"guest", guest, &save, 0, true},
		{"member", member, &save, 0, true},
		{"paying, no addon yet", member, &stremio, 2, true},
		{"paying, with the addon", member, &save, 2, false},
	} {
		tier.Id = c.tier
		_, card = watch(c.u, nextstep.ArmTreatment, c.main, 50)
		if got := steps(card); !slices.Equal(got, []string{"watch", "where", "bye", string(c.main.Key)}) {
			t.Errorf("%s: steps %v", c.name, got)
		}
		tv := tag(c.name, card, `<[a-z]+ [^>]*data-umami-event-action="tv"[^>]*>`)
		has(c.name, tv, `data-umami-event="next-step-click"`, `data-umami-event-step="where"`, `data-umami-event-surface="download"`, `data-umami-event-arm="treatment"`)
		class := `class="btn btn-ghost border border-w-line"`
		has(c.name, tv, class)
		has(c.name, tag(c.name, card, `<button [^>]*data-next-step-answer="device"[^>]*>`), class)
		if c.link {
			has(c.name, tv, `<a `, `href="/ru/stremio/configure"`)
			// lib/umami.js holds a plain link until its event is sent.
			hasNot(c.name, tv, "data-async-target", "target=", "data-next-step-answer")
		} else {
			has(c.name, tv, `<button type="button"`, `data-next-step-answer="tv"`)
			hasNot(c.name, card, "/stremio/configure")
		}
	}
	tier.Id = 0

	_, card = watch(guest, nextstep.ArmControl, &save, 50)
	if got := regexp.MustCompile(`data-step="[^"]*"`).FindAllString(card, -1); !slices.Equal(got, []string{`data-step="watch"`, `data-step="save"`}) {
		t.Errorf("control: steps %v", got)
	}
	hasNot("control watch", card, "data-dismiss-key", "<button", "<h2", "<p")

	// A view script starts on its parent (lib/av.js): that has to be the card.
	funcs["asset"] = func(p string) template.HTML { return template.HTML("[asset:" + p + "]") }
	alone, err := template.New("download.html").Funcs(funcs).ParseFiles("../../templates/partials/next_step/download.html", "../../templates/partials/offer/speed-cta.html", "../../templates/partials/icons.html")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	for _, arm := range []string{nextstep.ArmTreatment, nextstep.ArmControl} {
		gd := intentPage("", false)
		gd.NextDownload = onboarding.NextSteps{Main: &save}
		ctx := pageContext("ru", gd)
		ctx.Arm = arm
		out := execute(t, alone, "next_step/download", ctx)
		if !regexp.MustCompile(`\[asset:after_download\.js\]\s*</div>\s*$`).MatchString(out) {
			t.Errorf("%s: the script is not the card's last child:\n%s", arm, out)
		}
	}
}

// The watch step sells every video's speed under the one it starts: to a guest
// and a free account, first in its lower row and an outline, the step's own
// button still before it. To nobody on a plan, and on no other step.
func TestWatchStepPlanButton(t *testing.T) {
	const nb, nobr = "\u00a0", "\u2060"
	const speed = "Все видео до 50" + nb + "Мбит/" + nobr + "с" + nb + "— "
	offers := windowOffers(func(c *payments.Catalog) { c.Tiers[2].DownloadRate = new(int64(50)) })
	guest, free := &auth.User{}, signedIn
	for name, c := range map[string]struct {
		user   *auth.User
		claims *claims.Data
		offers *offer.Service
		want   string // the link's address, target and words; "" for no button
	}{
		"a guest":            {guest, freeViewer, offers, "/ru/trial?from=download-watch trial " + speed + "7" + nb + "дней" + nb + "бесплатно"},
		"a free account":     {free, freeViewer, offers, "/ru/trial?from=download-watch trial " + speed + "7" + nb + "дней" + nb + "бесплатно"},
		"had the trial":      {free, formerViewer, offers, "/ru/donate donate " + speed + "$5" + nb + "в" + nb + "месяц"},
		"on a plan":          {free, memberViewer, offers, ""},
		"no claims to go by": {free, nil, offers, ""},
		"nothing on sale":    {guest, freeViewer, nil, ""},
	} {
		tpl := resourceTemplates(t).Funcs(template.FuncMap{"speedCTA": offer.NewHelper(c.offers, nil).SpeedCTA})
		gd := intentPage("", false)
		gd.NextDownload, gd.Watch = onboarding.NextSteps{Main: &onboarding.Step{Key: onboarding.StepSave}}, &WatchOffer{Mbps: 50}
		ctx := pageContext("ru", gd)
		ctx.User, ctx.Claims, ctx.Arm, ctx.Path = c.user, c.claims, nextstep.ArmTreatment, "/"+intentHash
		card := execute(t, tpl, "next_step/download", ctx)

		got := ""
		for _, m := range regexp.MustCompile(`(<a [^>]*offer-card-plan[^>]*>)([^<]*)</a>`).FindAllStringSubmatch(card, -1) {
			l := offertest.Links(m[1])[0]
			got += l.Href + " " + l.Target + " " + html.UnescapeString(m[2])
			for _, want := range []string{`class="btn btn-soft-cyan btn-glint btn-line offer-card-plan"`, `target="_blank"`, `data-umami-event="next-step-click"`,
				`data-umami-event-step="watch"`, `data-umami-event-surface="download"`, `data-umami-event-arm="treatment"`, `data-umami-event-action="trial"`} {
				if !strings.Contains(m[1], want) {
					t.Errorf("%s: no %s on %s", name, want, m[1])
				}
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
		if c.want == "" {
			continue
		}
		step := strings.Split(card, "<div data-step=")[1]
		// The status box keeps its own offer down by it, and only on this step.
		if n := strings.Count(card, `data-upsell-surface="download-watch"`); n != 1 || !strings.Contains(step, "data-upsell-surface") {
			t.Errorf("%s: the watch step is not marked as an offer (%d)", name, n)
		}
		if !strings.HasPrefix(step, `"watch"`) || !regexp.MustCompile(`<div class="offer-card-foot">\s*<a class="[^"]*offer-card-plan"`).MatchString(step) {
			t.Errorf("%s: not first under the watch step:\n%s", name, step)
		}
		if first := regexp.MustCompile(`<(a|button) [^>]*>`).FindString(step); !strings.Contains(first, "data-next-step-watch") {
			t.Errorf("%s: the focus would go to %s", name, first)
		}
	}
}

// The control group's marker, byte for byte: how the card looks to the others
// is no reason for it to change. The golden is not recorded again.
func TestAfterDownloadControlIsUnchanged(t *testing.T) {
	tpl := resourceTemplates(t).Funcs(template.FuncMap{"asset": func(p string) template.HTML { return template.HTML("[asset:" + p + "]") }})
	save, stremio := &onboarding.Step{Key: onboarding.StepSave}, &onboarding.Step{Key: onboarding.StepStremio}
	var b strings.Builder
	for _, c := range []struct {
		name  string
		user  *auth.User
		main  *onboarding.Step
		watch *WatchOffer
	}{
		{"guest, save", &auth.User{}, save, nil},
		{"guest, watch and save", &auth.User{}, save, &WatchOffer{Mbps: 50}},
		{"member, stremio", signedIn, stremio, nil},
	} {
		gd := intentPage("", false)
		gd.NextDownload, gd.Watch = onboarding.NextSteps{Main: c.main}, c.watch
		ctx := pageContext("ru", gd)
		ctx.User, ctx.Arm, ctx.Path = c.user, nextstep.ArmControl, "/"+intentHash
		b.WriteString("=== " + c.name + "\n" + execute(t, tpl, "next_step/download", ctx))
	}
	const golden = "testdata/next_step_control.golden.html"
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if b.String() != string(want) {
		t.Errorf("the control marker changed from %s:\n%s", golden, b.String())
	}
}

// savesAtSignIn: the card's save is a link to the library's login and back to
// the page, and names the torrent for lib/saveAtSignIn.js. It is the card's only
// link.
func savesAtSignIn(t *testing.T, name, card string) {
	t.Helper()
	asyncLinks(t, name, card, 1)
	m := regexp.MustCompile(`<a [^>]*href="([^"]*/login[^"]*)"[^>]*>`).FindStringSubmatch(card)
	if m == nil {
		t.Fatalf("%s: no sign-in link:\n%s", name, card)
	}
	if !strings.Contains(m[0], ` data-save-at-sign-in="`+intentHash+`"`) || !strings.Contains(m[0], `event-action="save"`) {
		t.Errorf("%s: %s", name, m[0])
	}
	l, err := url.Parse(html.UnescapeString(m[1]))
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != "/ru/login" || l.Query().Get("from") != "library" || l.Query().Get("return-url") != "/ru/"+intentHash {
		t.Errorf("%s: %s", name, l)
	}
}

// The end of a video that is no demo: the file card says of which kind, and
// carries the card the player may draw over the picture: save next to Watch
// again and Not now, of which the player shows one. The control group gets the
// attribute and no card.
func TestEndCardForAFilm(t *testing.T) {
	tpl := resourceTemplates(t)
	tr := intentFuncs(t)["t"].(func(string, string) string)
	text := func(key string) string { return template.HTMLEscapeString(tr("ru", key)) }

	guest, member := &auth.User{}, signedIn
	save := &onboarding.Step{Key: onboarding.StepSave}

	render := func(u *auth.User, arm string, step *onboarding.Step, edit func(*GetData)) string {
		gd := intentPage("", false)
		gd.NextVideoEnd = onboarding.NextSteps{Main: step}
		if edit != nil {
			edit(gd)
		}
		ctx := pageContext("ru", gd)
		ctx.User, ctx.Arm, ctx.Path = u, arm, "/"+intentHash
		out := execute(t, tpl, "file", ctx)
		if strings.Contains(out, text("onboarding.whatsNext")) {
			t.Errorf("the card has a heading of its own:\n%s", out)
		}
		return out
	}
	endKind := func(name, out, want string) {
		t.Helper()
		root := regexp.MustCompile(`<div class="group/card[^>]*>`).FindString(out)
		got := ""
		if m := regexp.MustCompile(` data-end-kind="([^"]*)"`).FindStringSubmatch(root); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%s: end kind %q, want %q: %s", name, got, want, root)
		}
	}
	// card is the one save template; every element of it that does something
	// names the event, the kind of end and its action.
	card := func(name, out, kind string) string {
		t.Helper()
		const tag = `<template data-demo-end data-step="save">`
		actions := []string{"save", "replay", "later"}
		if n := strings.Count(out, tag); n != 1 {
			t.Fatalf("%s: %d of %s:\n%s", name, n, tag, out)
		}
		c := between(out, tag, "</template>")
		var got []string
		for _, el := range regexp.MustCompile(`<(a|button) [^>]*>`).FindAllString(c, -1) {
			m := regexp.MustCompile(`data-umami-event="demo-end" data-umami-event-kind="` + kind + `" data-umami-event-action="([^"]*)"`).FindStringSubmatch(el)
			if m == nil {
				t.Errorf("%s: no demo-end event of kind %s on %s", name, kind, el)
				continue
			}
			got = append(got, m[1])
		}
		if !slices.Equal(got, actions) {
			t.Errorf("%s: actions %v, want %v", name, got, actions)
		}
		for _, never := range []string{"data-dismiss-key", "data-hint", "_csrf"} {
			if strings.Contains(c, never) {
				t.Errorf("%s: has %q:\n%s", name, never, c)
			}
		}
		// What the player looks for, each on its own element.
		for _, el := range []string{
			`<(a|form) [^>]*data-demo-save[ >]`,
			`<button [^>]*data-demo-replay [^>]*data-umami-event-action="replay">` + text("nextStep.videoEnd.replay") + `</button>`,
			`<button [^>]*data-demo-later [^>]*data-umami-event-action="later">` + text("nextStep.download.notNow") + `</button>`,
		} {
			if n := len(regexp.MustCompile(el).FindAllString(c, -1)); n != 1 {
				t.Errorf("%s: %d of %s:\n%s", name, n, el, c)
			}
		}
		// Side by side: one under the other they do not fit a phone's player.
		if row := between(c, `<div class="wt-page-card-row">`, "</div>"); strings.Count(row, "data-umami-event-action=") != len(actions) {
			t.Errorf("%s: a button outside the row:\n%s", name, c)
		}
		return c
	}
	has := func(name, s string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(s, w) {
				t.Errorf("%s: no %q:\n%s", name, w, s)
			}
		}
	}
	hasNot := func(name, s string, not ...string) {
		t.Helper()
		for _, w := range not {
			if strings.Contains(s, w) {
				t.Errorf("%s: has %q:\n%s", name, w, s)
			}
		}
	}

	out := render(guest, nextstep.ArmTreatment, save, nil)
	endKind("guest save", out, "film")
	c := card("guest save", out, "film")
	has("guest save", c, text("nextStep.download.title"), text("nextStep.videoEnd.text"))
	hasNot("guest save", c, "<form", "/lib/add")
	savesAtSignIn(t, "guest save", c)

	out = render(member, nextstep.ArmTreatment, save, nil)
	endKind("member save", out, "film")
	c = card("member save", out, "film")
	has("member save", c, `action="/ru/lib/add"`, `data-async-target="#library-button"`, `data-async-push-state="false"`,
		`name="resource_id" value="`+intentHash+`"`, text("nextStep.download.title"), text("nextStep.videoEnd.text"),
		// What the player says of the save.
		`data-saved="`+text("toast.addedToLibrary")+`"`, `data-failed="`+text("error.generic")+`"`)
	hasNot("member save", c, "/login", "data-save-at-sign-in")

	for name, out := range map[string]string{
		"no step":    render(guest, nextstep.ArmTreatment, nil, nil),
		"other step": render(member, nextstep.ArmTreatment, &onboarding.Step{Key: onboarding.StepStremio}, nil),
		"control":    render(guest, nextstep.ArmControl, save, nil),
	} {
		endKind(name, out, "film")
		hasNot(name, out, "data-demo-end")
	}

	// Sample.mp4 as one of two episodes of a series.
	series := func(sample, other int16) func(*GetData) {
		return func(gd *GetData) {
			season, path, rest := int16(1), gd.Item.PathStr, "/Sample/Other.mp4"
			gd.Series = &models.Series{Episodes: []*models.Episode{
				{Season: &season, Episode: &sample, Path: &path},
				{Season: &season, Episode: &other, Path: &rest},
			}}
		}
	}
	hasNot("control episode", render(guest, nextstep.ArmControl, save, series(1, 2)), "data-demo-end")
	// For the last episode too, which in fullscreen ends under this card.
	out = render(guest, nextstep.ArmTreatment, save, series(1, 2))
	endKind("episode", out, "episode")
	card("episode", out, "episode")
	out = render(guest, nextstep.ArmTreatment, save, series(2, 1))
	endKind("last episode", out, "last-episode")
	card("last episode", out, "last-episode")

	out = render(guest, nextstep.ArmTreatment, save, func(gd *GetData) { gd.Item.MediaFormat = ra.Audio })
	endKind("audio", out, "")
	hasNot("audio", out, "data-demo-end")
}
