package sharecard

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/image/font"
)

// fakeThumb is a 16:9 stand-in for a yt-dlp thumbnail, with an off-center block
// so a crop that loses the subject is visible in a dumped card.
func fakeThumb(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(40 + x*80/w), uint8(60 + y*90/h), 120, 255})
		}
	}
	draw.Draw(img, image.Rect(w/3, h/3, 2*w/3, 2*h/3), image.NewUniform(color.RGBA{0xd9, 0x77, 0x57, 0xff}), image.Point{}, draw.Src)
	return img
}

// TestRender: a 1200x1200 JPEG (the square iMessage never crops), with or
// without a thumbnail; a missing thumbnail falls back to a text-only card
// rather than a broken unfurl. $PEEQ_CARD_DUMP=<dir> writes the cards out.
func TestRender(t *testing.T) {
	for _, tc := range []struct {
		name  string
		thumb image.Image
	}{
		{"card-with-thumb.jpg", fakeThumb(1280, 720)},
		{"card-no-thumb.jpg", nil},
	} {
		b, err := Render(tc.thumb, "How the Voyager 1 flight team debugged a 15-billion-kilometre memory fault", "Scott Manley · 22 min")
		if err != nil {
			t.Fatalf("%s: Render: %v", tc.name, err)
		}
		if dir := os.Getenv("PEEQ_CARD_DUMP"); dir != "" {
			_ = os.WriteFile(filepath.Join(dir, tc.name), b, 0o644)
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: decode: %v", tc.name, err)
		}
		if got := img.Bounds(); got.Dx() != canvas || got.Dy() != canvas {
			t.Fatalf("%s: bounds = %v, want %dx%d", tc.name, got, canvas, canvas)
		}
		if uniformBG(img) {
			t.Fatalf("%s: card is a flat background, nothing was drawn", tc.name)
		}
	}
}

func TestCoverCrop_matchesTargetAspectAndStaysInBounds(t *testing.T) {
	cases := []struct{ w, h int }{{1280, 720}, {720, 1280}, {1000, 1000}, {3840, 1080}}
	for _, c := range cases {
		src := image.Rect(0, 0, c.w, c.h)
		got := coverCrop(src, thumbW, thumbH)
		if !got.In(src) {
			t.Fatalf("crop %v escapes source %v", got, src)
		}
		// Aspect within one pixel of 16:9 (integer division rounds).
		want := float64(thumbW) / float64(thumbH)
		if ratio := float64(got.Dx()) / float64(got.Dy()); ratio < want*0.99 || ratio > want*1.01 {
			t.Fatalf("crop of %v has aspect %.3f, want ~%.3f", src, ratio, want)
		}
	}
}

func TestWrap_ellipsizesWhenTextOutrunsTheLines(t *testing.T) {
	lines := wrap(titleFace, strings.Repeat("supercalifragilistic ", 30), canvas-2*margin, 2)
	if len(lines) != 2 || !strings.HasSuffix(lines[1], "…") {
		t.Fatalf("got %q, want two lines ending in an ellipsis", lines)
	}
	for _, l := range lines {
		if w := font.MeasureString(titleFace, l).Round(); w > canvas-2*margin {
			t.Fatalf("line %q measures %d, wider than the %d box", l, w, canvas-2*margin)
		}
	}
}

// Two unfurlers asking for a card at once is the normal case, and a font.Face
// is not safe for concurrent use. Run under -race this fails without the lock.
func TestRender_isSafeToCallConcurrently(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			if _, err := Render(nil, strings.Repeat("A title to wrap ", i+1), "Channel · 10 min"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

// uniformBG reports whether every sampled pixel is still the background color.
func uniformBG(img image.Image) bool {
	near := func(a uint32, b uint8) bool { d := int(a>>8) - int(b); return d <= 6 && d >= -6 }
	for y := 0; y < canvas; y += 7 {
		for x := 0; x < canvas; x += 7 {
			r, g, b, _ := img.At(x, y).RGBA()
			if !near(r, colBG.R) || !near(g, colBG.G) || !near(b, colBG.B) {
				return false
			}
		}
	}
	return true
}
