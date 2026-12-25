package template_test

import (
	"bytes"
	"fmt"
	"html/template"
	"os"
	"regexp"
	"strings"
	"testing"

	uuid "github.com/satori/go.uuid"
	proto "github.com/webtor-io/claims-provider/proto"

	"github.com/webtor-io/web-ui/jobs/scripts"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/auth"
	"github.com/webtor-io/web-ui/services/claims"
	"github.com/webtor-io/web-ui/services/i18n"
	"github.com/webtor-io/web-ui/services/nextstep"
	"github.com/webtor-io/web-ui/services/offer"
	"github.com/webtor-io/web-ui/services/web"
)

// gracePopup is the popup at the end of the free window (#grace-cta).
var gracePopup = regexp.MustCompile(`(?s)<dialog class="modal" id="grace-cta".*?</dialog>`)

// popupViewer is a free viewer's page in the arm, a guest's or an account's.
func popupViewer(lang, arm string, signedIn bool) *web.Context {
	c := &web.Context{Lang: lang, Arm: arm, User: &auth.User{}, ApiClaims: &api.Claims{Rate: "5M"},
		Claims: &claims.Data{Context: &proto.Context{Tier: &proto.Tier{Name: "free"}}}}
	if signedIn {
		c.User.ID = uuid.NewV4()
	}
	return c
}

// popupStream is a file known to need more than the plan's speed, with the
// free window of applyGraceRules.
func popupStream(svc *i18n.Service, c *web.Context) *scripts.StreamContent {
	sc := graceStream(scripts.NewCapCard(svc, c))
	sc.StatusOverCap = true
	return sc
}

// popupTemplate is capCardTemplate telling a guest from an account.
func popupTemplate(t *testing.T, svc *i18n.Service, o *offer.Offer) *template.Template {
	t.Helper()
	return capCardTemplate(t, svc, o).Funcs(template.FuncMap{"hasAuth": (&web.Helper{}).HasAuth})
}

// renderPopupView is the stream's whole view for the viewer of c.
func renderPopupView(t *testing.T, tpl *template.Template, c *web.Context, sc *scripts.StreamContent) string {
	t.Helper()
	c.Data = sc
	var b bytes.Buffer
	if err := tpl.ExecuteTemplate(&b, "main", c); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The control group's popup, and everybody's where nothing is on sale, byte for
// byte as it was before there was a try of a film: the whole view in English,
// a guest's and an account's, and the popup alone in every language and for
// every state of the promo plan. The golden is not recorded again.
func TestGracePopupControlIsUnchanged(t *testing.T) {
	const golden, noSale = "testdata/grace_popup_control.golden.html", "=== nothing on sale\n"
	svc := i18n.New(os.DirFS("../../locales"))
	popup := func(b *strings.Builder, name, lang, arm string, o *offer.Offer, freeRate int) {
		c := popupViewer(lang, arm, false)
		sc := popupStream(svc, c)
		sc.GraceFreeRateMbps = freeRate
		p := gracePopup.FindString(renderPopupView(t, popupTemplate(t, svc, o), c, sc))
		if p == "" {
			t.Fatalf("%s, %s: no popup", name, lang)
		}
		fmt.Fprintf(b, "=== popup, %s, %s\n%s\n", name, lang, p)
	}
	render := func(b *strings.Builder, arm string, o *offer.Offer) {
		for _, signedIn := range []bool{false, true} {
			c := popupViewer("en", arm, signedIn)
			fmt.Fprintf(b, "=== view, signed in %v\n%s\n", signedIn, renderPopupView(t, popupTemplate(t, svc, o), c, popupStream(svc, c)))
		}
		for _, lang := range i18n.SupportedLangs {
			popup(b, "a guest", lang, arm, o, 5)
		}
	}
	var control, treatment strings.Builder
	render(&control, nextstep.ArmControl, trialOffer)
	popup(&control, "no trial to start", "en", nextstep.ArmControl, checkoutOffer, 5)
	popup(&control, "no checkout", "en", nextstep.ArmControl, donateOffer, 5)
	popup(&control, "the plan's speed not known", "en", nextstep.ArmControl, trialOffer, 0)
	control.WriteString(noSale)
	render(&control, nextstep.ArmControl, nil)
	render(&treatment, nextstep.ArmTreatment, nil)

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if control.String() != string(want) {
		t.Errorf("control changed from %s:\n%s", golden, control.String())
	}
	if _, w, _ := strings.Cut(string(want), noSale); treatment.String() != w {
		t.Errorf("nothing on sale: changed from %s:\n%s", golden, treatment.String())
	}
}
