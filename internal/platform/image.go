package platform

import (
	"context"
	"math"
)

// WebPQuality is used for every re-encoded image.
const WebPQuality = 82

// ImageSize is the size of an image in pixels. A size found in a malformed file
// may be zero or NaN.
type ImageSize struct{ Width, Height float64 }

// ImageProcessor re-encodes images.
type ImageProcessor interface {
	// CompressToWebP scales the image to target, or keeps its size if target is
	// nil.
	CompressToWebP(ctx context.Context, data []byte, target *ImageSize) ([]byte, error)
}

// SizeLimits bounds the size of an image. Limits that are nil do not apply.
type SizeLimits struct {
	MaxLongEdge  *float64
	MaxShortEdge *float64
	MaxArea      *float64
}

// FitWithin returns size, scaled down proportionally as far as limits require.
func FitWithin(size ImageSize, limits SizeLimits) ImageSize {
	w, h := size.Width, size.Height
	scale := 1.0
	if limits.MaxLongEdge != nil {
		scale = math.Min(scale, *limits.MaxLongEdge/math.Max(w, h))
	}
	if limits.MaxShortEdge != nil {
		scale = math.Min(scale, *limits.MaxShortEdge/math.Min(w, h))
	}
	if limits.MaxArea != nil {
		scale = math.Min(scale, math.Sqrt(*limits.MaxArea/(w*h)))
	}
	if scale >= 1 {
		return size
	}
	return ImageSize{jsRound(w * scale), jsRound(h * scale)}
}

// jsRound is JavaScript's Math.round: the nearest integer, with ties going
// toward +Infinity.
func jsRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) || x == 0 {
		return x
	}
	if x > 0 && x < 0.5 || x < 0 && x >= -0.5 {
		return math.Copysign(0, x)
	}
	floor := math.Floor(x)
	if x-floor >= 0.5 {
		return floor + 1
	}
	return floor
}
