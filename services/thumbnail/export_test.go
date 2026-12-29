package thumbnail

import (
	"context"
	"testing"
)

// What the tests outside the package reach of it.
var (
	PosterURL       = posterURL
	ClipFrameOffset = clipFrameOffset
	CheckImage      = checkImage
)

const (
	MaxFramePixels     = maxFramePixels
	FFmpegMaxOffsetSec = ffmpegMaxOffsetSec
)

// FakeFFmpeg stands in for ffmpeg until the test ends: out is every run's
// stdout, and each run's args go to the list returned. macOS refuses ffmpeg's
// address-space cap, so the real one runs on Linux only.
func FakeFFmpeg(t *testing.T, out []byte) *[][]string {
	t.Helper()
	var runs [][]string
	old := runFFmpeg
	runFFmpeg = func(_ context.Context, args ...string) ([]byte, error) {
		runs = append(runs, args)
		return out, nil
	}
	t.Cleanup(func() { runFFmpeg = old })
	return &runs
}
