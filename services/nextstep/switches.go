package nextstep

import (
	log "github.com/sirupsen/logrus"
	"github.com/urfave/cli"
)

// Switches turns on the next-step cards and the one-hint rule, each on its own.
// Its methods are template helpers; nil and the zero value are all off.
type Switches struct{ Download, VideoEnd, OneHint bool }

// NewSwitches reads the flags and says at start what is on.
func NewSwitches(c *cli.Context) *Switches {
	s := &Switches{
		Download: c.Bool(downloadFlag),
		VideoEnd: c.Bool(videoEndFlag),
		OneHint:  c.Bool(oneHintFlag),
	}
	onOff := map[bool]string{true: "on", false: "off"}
	log.WithFields(log.Fields{
		"download":  onOff[s.Download],
		"video_end": onOff[s.VideoEnd],
		"one_hint":  onOff[s.OneHint],
	}).Info("next steps")
	return s
}

func (s *Switches) NextStepDownload() bool { return s != nil && s.Download }

func (s *Switches) NextStepVideoEnd() bool { return s != nil && s.VideoEnd }

func (s *Switches) OneHintOn() bool { return s != nil && s.OneHint }
