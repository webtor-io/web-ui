// Package nextstep splits browsers into those who see the next-step
// surfaces and a control group who see the site without them, so the
// surfaces' effect can be measured.
package nextstep

import "github.com/urfave/cli"

const (
	controlPctFlag      = "next-step-control-pct"
	controlPctAfterFlag = "next-step-control-pct-after"
	controlSwitchAtFlag = "next-step-control-switch-at"
)

func RegisterFlags(f []cli.Flag) []cli.Flag {
	return append(f,
		cli.IntFlag{
			Name:   controlPctFlag,
			Usage:  "share of browsers (0-100) that see the site without the next-steps surfaces (docs/analytics.md)",
			EnvVar: "NEXT_STEP_CONTROL_PCT",
		},
		cli.IntFlag{
			Name:   controlPctAfterFlag,
			Usage:  "control share from NEXT_STEP_CONTROL_SWITCH_AT on; not above NEXT_STEP_CONTROL_PCT",
			EnvVar: "NEXT_STEP_CONTROL_PCT_AFTER",
		},
		cli.StringFlag{
			Name:   controlSwitchAtFlag,
			Usage:  "RFC 3339 time the control share drops to NEXT_STEP_CONTROL_PCT_AFTER; empty: never",
			EnvVar: "NEXT_STEP_CONTROL_SWITCH_AT",
		},
	)
}
