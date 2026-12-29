package server

import (
	"image"
	"image/color"
	"testing"

	"github.com/gen2brain/gav1d/avif"
	"github.com/whhhh1500/goimgtools"
	"github.com/whhhh1500/goimgtools/pipeline"
)

func TestAVIFColorProfile(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.SetNRGBA(0, 0, color.NRGBA{204, 102, 51, 255})
	for _, ci := range []avif.ColorInfo{
		{ICCP: goimgtools.ProfileDisplayP3()},
		{Primaries: 12, Transfer: 13},
	} {
		recipe := goimgtools.FromSource(func(env *pipeline.Env) (pipeline.Source, error) { return avifPixels(img, ci, env), nil })
		converted, err := recipe.ToSRGB().ToImage()
		if err != nil {
			t.Fatal(err)
		}
		// Sharp 0.35.6 maps this exact ICC profile to (219,94,32).
		// The ICC interpolator may round the blue channel one level either way.
		c := color.NRGBAModel.Convert(converted.At(0, 0)).(color.NRGBA)
		if c.R != 219 || c.G != 94 || c.B < 31 || c.B > 33 || c.A != 255 {
			t.Errorf("Display P3 to sRGB: got %v", c)
		}
	}
}
