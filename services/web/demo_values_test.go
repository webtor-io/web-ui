package web

import (
	"flag"
	"strings"
	"testing"

	"github.com/urfave/cli"
	"github.com/webtor-io/web-ui/services/common"
)

// The demo values come from the deployment alone: none given, the helper
// has none -- no demo, no hash, no file -- and given, DEMO_MAGNET's infohash
// as the form reads it (lower case), DEMO_FILE from the torrent's root.
func TestDemoValuesFromFlags(t *testing.T) {
	const hash = "13579bdf02468ace13579bdf02468ace13579bdf"
	helper := func(args ...string) *Helper {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		for _, f := range common.RegisterFlags(nil) {
			f.Apply(fs)
		}
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		return NewHelper(cli.NewContext(cli.NewApp(), fs, nil), nil, nil)
	}
	h := helper()
	if h.DemoMagnet() != "" || h.DemoTorrent() != "" || h.DemoHash() != "" || h.DemoFile() != "" || h.DemoIMDBID() != "" || len(h.DemoExamples()) != 0 {
		t.Errorf("no flags: %q %q %q %q %q %v", h.DemoMagnet(), h.DemoTorrent(), h.DemoHash(), h.DemoFile(), h.DemoIMDBID(), h.DemoExamples())
	}
	magnet := "magnet:?xt=urn:btih:" + strings.ToUpper(hash) + "&dn=Sample"
	h = helper("--"+common.DemoMagnetFlag, magnet, "--"+common.DemoFileFlag, "Sample/sample.mp4", "--"+common.DemoIMDBIDFlag, "tt0000001")
	if h.DemoHash() != hash {
		t.Errorf("hash %q, want %q", h.DemoHash(), hash)
	}
	if h.DemoFile() != "/Sample/sample.mp4" || h.DemoFileName() != "sample.mp4" || h.Pwd(h.DemoFile()) != "/Sample" {
		t.Errorf("file %q, name %q, pwd %q", h.DemoFile(), h.DemoFileName(), h.Pwd(h.DemoFile()))
	}
	if got := h.DemoExamples(); len(got) != 1 || got[0].URL != magnet {
		t.Errorf("examples %v, want DEMO_MAGNET alone", got)
	}
	if h.DemoIMDBID() != "tt0000001" {
		t.Errorf("imdb %q", h.DemoIMDBID())
	}
	if h := helper("--"+common.DemoMagnetFlag, "not a magnet"); h.DemoHash() != "" {
		t.Errorf("a magnet without an infohash: hash %q", h.DemoHash())
	}
}
