package thumbnail_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"testing"
	"time"

	"github.com/webtor-io/web-ui/models"
	"github.com/webtor-io/web-ui/models/pgtest"
	"github.com/webtor-io/web-ui/services/api"
	"github.com/webtor-io/web-ui/services/thumbnail"
	"github.com/webtor-io/web-ui/services/thumbnail/thumbtest"
)

const (
	panicMagic = "\x00THUMBNAIL-DECODE-PANIC\x00"
	slowMagic  = "\x00THUMBNAIL-DECODE-SLOW\x00"
)

// slowDecodes gets a value when a slowMagic picture starts to decode; the
// decoder returns once it can put one into slowDone.
var slowDecodes, slowDone = make(chan struct{}, 8), make(chan struct{})

func init() {
	image.RegisterFormat("decode-panic", panicMagic,
		func(io.Reader) (image.Image, error) { panic("crafted image") },
		func(io.Reader) (image.Config, error) { panic("crafted image") })
	image.RegisterFormat("png", slowMagic,
		func(io.Reader) (image.Image, error) {
			slowDecodes <- struct{}{}
			slowDone <- struct{}{}
			return image.NewGray(image.Rect(0, 0, 1, 1)), nil
		},
		func(io.Reader) (image.Config, error) { return image.Config{Width: 1, Height: 1}, nil })
}

// One picture is decoded at a time, whatever number of torrents bring one:
// the next waits for its turn, no longer than its own ctx.
func TestImagesDecodeOneAtATime(t *testing.T) {
	check := func(ctx context.Context) chan error {
		ch := make(chan error, 1)
		go func() {
			_, _, err := thumbnail.CheckImage(ctx, []byte(slowMagic), 1)
			ch <- err
		}()
		return ch
	}
	first := check(context.Background())
	<-slowDecodes
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	impatient, second := check(ctx), check(context.Background())
	select {
	case err := <-impatient:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the one whose time ran out: %v, want its deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the one whose time ran out decodes beside the first")
	}
	select {
	case <-slowDecodes:
		t.Error("two pictures decode at once")
	case <-time.After(100 * time.Millisecond):
	}
	for _, ch := range []chan error{first, second} {
		<-slowDone
		if err := <-ch; err != nil {
			t.Error(err)
		}
	}
}

// jpegOfScans is a progressive JPEG of n empty passes over 4 MP, about 4 ms
// and 20 bytes each.
func jpegOfScans(n int) []byte {
	const side = 2000
	seg := func(marker byte, b ...byte) []byte {
		return append([]byte{0xff, marker, byte((len(b) + 2) >> 8), byte(len(b) + 2)}, b...)
	}
	const blocks = (side / 8) * (side / 8)
	b := []byte{0xff, 0xd8}
	b = append(b, seg(0xdb, append([]byte{0}, bytes.Repeat([]byte{1}, 64)...)...)...)
	b = append(b, seg(0xc2, 8, side>>8, side&0xff, side>>8, side&0xff, 1, 1, 0x11, 0)...)
	// One code each: DC "no difference", AC "end of band for 16384 blocks or more".
	counts := append([]byte{1}, make([]byte, 15)...)
	b = append(b, seg(0xc4, append(append([]byte{0x00}, counts...), 0x00)...)...)
	b = append(b, seg(0xc4, append(append([]byte{0x10}, counts...), 0xe0)...)...)
	b = append(b, seg(0xda, 1, 1, 0, 0, 0, 0)...)
	b = append(b, make([]byte, blocks/8+1)...)
	for range n {
		b = append(b, seg(0xda, 1, 1, 0, 1, 63, 0)...)
		b = append(b, make([]byte, (blocks/16384+1)*15/8+2)...)
	}
	return append(b, 0xff, 0xd9)
}

// A picture made to keep the decoder busy gives the slot back when its time
// is up, not when it is done.
func TestImageDecodeEndsWithItsTime(t *testing.T) {
	if _, _, err := thumbnail.CheckImage(context.Background(), jpegOfScans(1), 4_000_000); err != nil {
		t.Fatalf("one pass: %v, want a picture", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := thumbnail.CheckImage(ctx, jpegOfScans(4000), 4_000_000)
	if d := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || d > 3*time.Second {
		t.Errorf("err %v after %v, want the deadline at once", err, d)
	}
}

// A torrent's own picture is stored only if it can be served: the bytes
// decide, not the name, which is poster.jpg in every case here. With nothing
// else in the torrent a refused one is ErrNoSource, with no row and no object
// left to fail the poster requests of the resource.
func TestImageFileMustDecode(t *testing.T) {
	db := pgtest.Start(t)
	pg := pgtest.CS(t, db)
	jpg := jpegOf(t)
	cut := pngOf(t, 32, 18)
	cut = cut[:len(cut)-20]
	if _, _, err := image.DecodeConfig(bytes.NewReader(cut)); err != nil {
		t.Fatalf("the cut png's header does not read: %v", err)
	}
	for i, c := range []struct {
		name   string
		body   []byte
		format string // "": refused
	}{
		{"jpeg", jpg, "jpg"},
		{"png under a jpg name", pngOf(t, 32, 18), "png"},
		// An album cover's size, which a video frame's limit would refuse.
		{"over a frame's limit", pngOf(t, 4097, 2160), "png"},
		{"not an image", []byte("<html>no picture</html>"), ""},
		{"cut", cut, ""},
		{"too many pixels", pngOf(t, 8000, 5001), ""},
		{"a decoder that panics", []byte(panicMagic), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			h := fmt.Sprintf("%s%02x", testHash[:38], 0xa0+i)
			f := startPrivateTorrent(t, c.body)
			s3, store := thumbtest.Start(t)
			_, err := thumbtest.Service(t, s3, pg, f.api(t)).Generate(ctx, &api.Claims{Uid: uidA}, h)
			row, rerr := models.GetThumbnailByResourceID(ctx, db, h)
			if rerr != nil {
				t.Fatal(rerr)
			}
			keys := store.Keys("thumbs")
			if c.format == "" {
				if !errors.Is(err, thumbnail.ErrNoSource) || row != nil || len(keys) != 0 {
					t.Errorf("err %v, row %+v, objects %v; want ErrNoSource and nothing stored", err, row, keys)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if row == nil || row.SourceKind != models.ThumbnailSourceImageFile || row.Format != c.format {
				t.Errorf("row %+v, want an image file of format %s", row, c.format)
			}
			if len(keys) != 1 || keys[0] != objectKey(c.body, c.format) {
				t.Errorf("objects %v, want the file as it came", keys)
			}
		})
	}
}
