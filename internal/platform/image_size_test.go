package platform

import (
	"encoding/base64"
	"math"
	"testing"
)

func TestDetectImageSizeTextParity(t *testing.T) {
	inf := math.Inf(1)
	for _, test := range []struct {
		name          string
		data          string
		ok            bool
		width, height float64
	}{
		{"pam width prefix", "P7WIDTH 10\nHEIGHT 20\n", false, 0, 0},
		{"pam negative width", "P7\nWIDTH -10\nHEIGHT 20\n", true, -10, 20},
		{"svg malformed number", `<svg width="1.2.3" height="10"></svg>`, false, 0, 0},
		{"svg malformed fraction", `<svg width=".5.5" height="10"></svg>`, false, 0, 0},
		{"svg round to zero uses viewBox", `<svg width="0.49999999999999994" height="10" viewBox="0 0 100 50"></svg>`, true, 20, 10},
		{"svg round to zero without viewBox", `<svg width="0.49999999999999994px" height="10px"></svg>`, false, 0, 0},
		{"svg viewBox leading comma with width", `<svg width="10" viewBox=",0,0,100,50"></svg>`, true, 10, inf},
		{"svg viewBox leading comma", `<svg viewBox=",0,0,100,50"></svg>`, true, 0, 100},
		{"svg mm units", `<svg width="8.069791666666667mm" height="10mm"></svg>`, true, 30, 38},
		{"svg m units", `<svg width="0.001984375m" height="10mm"></svg>`, true, 7, 38},
		{"svg width without viewBox", `<svg width="10"></svg>`, false, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			size, ok := DetectImageSize([]byte(test.data))
			if ok != test.ok {
				t.Fatalf("ok = %v, want %v (size %v)", ok, test.ok, size)
			}
			if !ok {
				return
			}
			if size.Width != test.width || size.Height != test.height {
				t.Errorf("got %vx%v, want %vx%v", size.Width, size.Height, test.width, test.height)
			}
		})
	}
}

func TestFitWithinRoundsLikeJavaScript(t *testing.T) {
	longEdge := 0.49999999999999994
	if got := FitWithin(ImageSize{1, 1}, SizeLimits{MaxLongEdge: &longEdge}); got != (ImageSize{0, 0}) {
		t.Errorf("maxLongEdge: got %v, want 0x0", got)
	}
	area := 0.24999999999999997
	if got := FitWithin(ImageSize{1, 1}, SizeLimits{MaxArea: &area}); got != (ImageSize{0, 0}) {
		t.Errorf("maxArea: got %v, want 0x0", got)
	}
}

func TestDetectImageSizeHEIFBoundaries(t *testing.T) {
	inputs := []struct {
		name          string
		base64        string
		ok            bool
		width, height float64
	}{
		{"empty irot at end", "AAAAEGZ0eXBhdmlmAAAAAAAAAEZtZXRhAAAAAAAAAA5waXRtAAAAAAABAAAALGlwcnAAAAAkaXBjbwAAABRpc3BlAAAAAAAAAGQAAABkAAAACGlyb3Q=", false, 0, 0},
		{"empty imir at end", "AAAAEGZ0eXBhdmlmAAAAAAAAAEZtZXRhAAAAAAAAAA5waXRtAAAAAAABAAAALGlwcnAAAAAkaXBjbwAAABRpc3BlAAAAAAAAAGQAAABkAAAACGltaXI=", false, 0, 0},
		{"second ftyp", "AAAAAGZ0eXAAAAAQZnR5cGF2aWYAAAAAAAAAPm1ldGEAAAAAAAAADnBpdG0AAAAAAAEAAAAkaXBycAAAABxpcGNvAAAAFGlzcGUAAAAAAAAAQAAAACA=", true, 64, 32},
		{"ipma entry spills past box", "AAAAEGZ0eXBhdmlmAAAAAAAAAHZtZXRhAAAAAAAAAA5waXRtAAAAAAABAAAAXGlwcnAAAABEaXBjbwAAAChjbGFwAAAAMgAAAAEAAAAyAAAAAQAAAAAAAAAAAAAAAAAAAAAAAAAUaXNwZQAAAAAAAADIAAAAyAAAABBpcG1hAAAAAAAAAAEAAQICAQ==", true, 50, 50},
		{"ipma ends after one entry", "AAAAEGZ0eXBhdmlmAAAAAAAAAHttZXRhAAAAAAAAAA5waXRtAAAAAAABAAAAYWlwcnAAAABEaXBjbwAAAChjbGFwAAAAMgAAAAEAAAAyAAAAAQAAAAAAAAAAAAAAAAAAAAAAAAAUaXNwZQAAAAAAAADIAAAAyAAAABVpcG1hAAAAAAAAAAIAAQICAQ==", true, 50, 50},
		{"ipma followed by free box in iprp", "AAAAEGZ0eXBhdmlmAAAAAAAAAINtZXRhAAAAAAAAAA5waXRtAAAAAAABAAAAaWlwcnAAAABEaXBjbwAAAChjbGFwAAAAMgAAAAEAAAAyAAAAAQAAAAAAAAAAAAAAAAAAAAAAAAAUaXNwZQAAAAAAAADIAAAAyAAAABVpcG1hAAAAAAAAAAIAAQICAQAAAAhmcmVl", true, 50, 50},
		{"ipma followed by free box after meta", "AAAAEGZ0eXBhdmlmAAAAAAAAAHttZXRhAAAAAAAAAA5waXRtAAAAAAABAAAAYWlwcnAAAABEaXBjbwAAAChjbGFwAAAAMgAAAAEAAAAyAAAAAQAAAAAAAAAAAAAAAAAAAAAAAAAUaXNwZQAAAAAAAADIAAAAyAAAABVpcG1hAAAAAAAAAAIAAQICAQAAAAhmcmVl", true, 50, 50},
	}
	for _, test := range inputs {
		t.Run(test.name, func(t *testing.T) {
			data, err := base64.StdEncoding.DecodeString(test.base64)
			if err != nil {
				t.Fatal(err)
			}
			size, ok := DetectImageSize(data)
			if ok != test.ok {
				t.Fatalf("ok = %v, want %v (size %v)", ok, test.ok, size)
			}
			if !ok {
				return
			}
			if size.Width != test.width || size.Height != test.height {
				t.Errorf("got %vx%v, want %vx%v", size.Width, size.Height, test.width, test.height)
			}
		})
	}
}
