package server

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/webp"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// Check interoperability independently of the reference encoder's byte stream.
func TestWebPConversion(t *testing.T) {
	nodeVectors(t, "compressToWebp", func(c *testvec.Case) {
		cache := new(memoryImages)
		out, err := NewImageProcessor(cache).CompressToWebP(c.Context(), c.Arg(0).([]byte), imageTarget(c.Arg(1)))
		if c.WantError() != nil {
			if err == nil || len(cache.stored) != 0 {
				c.Fatalf("invalid input: error %v, writes %d", err, len(cache.stored))
			}
			return
		}
		if err != nil {
			c.Fatal(err)
		}
		if len(cache.stored) != 1 || !bytes.Equal(out, cache.stored[0]) {
			c.Fatal("cache does not contain encoded image")
		}
		img, err := webp.Decode(bytes.NewReader(out))
		if err != nil {
			c.Fatal(err)
		}
		want := c.Field("output").(*jsonx.Object)
		c.Diff("width", want.Field("width"), img.Bounds().Dx())
		c.Diff("height", want.Field("height"), img.Bounds().Dy())
		c.Diff("alpha", want.Field("hasAlpha"), !img.(interface{ Opaque() bool }).Opaque())
		if string(out[12:16]) == "VP8X" && out[20]&(0x20|0x08|0x04|0x02) != 0 {
			c.Fatal("unexpected metadata or animation")
		}
	})
}

func TestWebPCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	cache := new(memoryImages)
	_, err := NewImageProcessor(cache).CompressToWebP(ctx, []byte("not decoded"), nil)
	if !errors.Is(err, context.Canceled) || len(cache.stored) != 0 {
		t.Fatalf("error %v, writes %d", err, len(cache.stored))
	}
}

func TestImageResizeAndCacheReuse(t *testing.T) {
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewGray(image.Rect(0, 0, 200, 100))); err != nil {
		t.Fatal(err)
	}
	cache := new(memoryImages)
	p := NewImageProcessor(cache)
	target := &platform.ImageSize{Width: 50, Height: 50}
	first, err := p.CompressToWebP(t.Context(), input.Bytes(), target)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(first))
	if err != nil || cfg.Width != 50 || cfg.Height != 25 {
		t.Fatalf("dimensions: %+v, %v", cfg, err)
	}
	if len(cache.stored) != 1 {
		t.Fatalf("cache writes = %d", len(cache.stored))
	}
	cache.hit = cache.stored[0]
	again, err := p.CompressToWebP(t.Context(), input.Bytes(), target)
	if err != nil || len(cache.stored) != 1 || !bytes.Equal(again, first) {
		t.Fatalf("cache reuse: writes = %d, error = %v", len(cache.stored), err)
	}
	original, err := NewImageProcessor(new(memoryImages)).CompressToWebP(t.Context(), input.Bytes(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err = webp.DecodeConfig(bytes.NewReader(original))
	if err != nil || cfg.Width != 200 || cfg.Height != 100 {
		t.Fatalf("original dimensions: %+v, %v", cfg, err)
	}
}

func TestJPEGThumbnailDoesNotCompleteMainScan(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 13, 7)), nil); err != nil {
		t.Fatal(err)
	}
	// The APP1 payload includes a secondary JPEG's end marker.
	data := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 6, 0xff, 0xd8, 0xff, 0xd9}, buf.Bytes()[2:buf.Len()-2]...)
	cache := new(memoryImages)
	if _, err := NewImageProcessor(cache).CompressToWebP(t.Context(), data, nil); err == nil || len(cache.stored) != 0 {
		t.Fatalf("truncated scan: error %v, writes %d", err, len(cache.stored))
	}
}

func TestJPEGColorProfiles(t *testing.T) {
	// Center pixels from Sharp 0.35.6, libvips 8.18.8 before WebP encoding.
	// ICC interpolation can round to an adjacent 8-bit channel value.
	for _, tc := range []struct {
		name  string
		width int
		rgb   [3]int
	}{
		{"jpeg cmyk", 96, [3]int{127, 127, 9}},
		{"jpeg cmyk", 48, [3]int{128, 129, 26}},
		{"jpeg cmyk", 24, [3]int{130, 133, 21}},
		{"jpeg cmyk", 12, [3]int{135, 141, 54}},
		{"jpeg display-p3 profile", 96, [3]int{117, 121, 91}},
		{"jpeg display-p3 profile", 48, [3]int{121, 128, 60}},
	} {
		size := float64(tc.width)
		img, err := webPPixels(t.Context(), imageVectorData(t, tc.name), &platform.ImageSize{Width: size, Height: size})
		if err != nil {
			t.Fatal(err)
		}
		b := img.Bounds()
		c := color.RGBAModel.Convert(img.At(b.Dx()/2, b.Dy()/2)).(color.RGBA)
		if b.Dx() != tc.width || c.A != 255 {
			t.Fatalf("%s: size %v, alpha %d", tc.name, b, c.A)
		}
		for i, v := range []uint8{c.R, c.G, c.B} {
			if d := int(v) - tc.rgb[i]; d < -1 || d > 1 {
				t.Errorf("%s width %d: center pixel %v, want %v", tc.name, tc.width, c, tc.rgb)
				break
			}
		}
	}
}
