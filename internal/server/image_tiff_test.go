package server

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"

	"github.com/whhhh1500/goimgtools"
	"golang.org/x/image/tiff"
)

func imageVectorData(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/vectors/compressToWebp.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name string
		Args []json.RawMessage
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		if tc.Name != name {
			continue
		}
		var input struct {
			Data []byte `json:"$bytes"`
		}
		if err := json.Unmarshal(tc.Args[0], &input); err != nil {
			t.Fatal(err)
		}
		return input.Data
	}
	t.Fatalf("missing image vector %q", name)
	return nil
}

func TestDecodeTIFFSharedTables(t *testing.T) {
	data := imageVectorData(t, "tiff")
	cfg, err := goimgtools.FromBytes(data).Metadata()
	if err != nil || cfg.Width != 64 || cfg.Height != 48 {
		t.Fatalf("config = %v, %v", cfg, err)
	}
	img, err := webPPixels(t.Context(), data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds() != image.Rect(0, 0, 64, 48) {
		t.Fatal(img.Bounds())
	}
}

func TestDecodeTIFFStrips(t *testing.T) {
	order := binary.BigEndian
	data := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 7}
	entry := func(tag, value uint16) {
		data = order.AppendUint16(data, tag)
		data = append(data, 0, 3, 0, 0, 0, 1)
		data = order.AppendUint16(data, value)
		data = append(data, 0, 0)
	}
	entry(256, 8)
	entry(257, 17)
	entry(259, 7)
	entry(262, 6)
	pair := func(tag uint16) int {
		entry(tag, 0)
		data[len(data)-5] = 2
		return len(data) - 4
	}
	offsets := pair(273)
	entry(278, 16)
	counts := pair(279)
	data = append(data, 0, 0, 0, 0)
	for i, h := range []int{16, 1} {
		src := image.NewRGBA(image.Rect(0, 0, 8, h))
		for j := range src.Pix {
			src.Pix[j] = byte(255 * i)
		}
		var buf bytes.Buffer
		if err := jpeg.Encode(&buf, src, nil); err != nil {
			t.Fatal(err)
		}
		order.PutUint16(data[offsets+i*2:], uint16(len(data)))
		order.PutUint16(data[counts+i*2:], uint16(buf.Len()))
		data = append(data, buf.Bytes()...)
	}
	img, err := webPPixels(t.Context(), data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if img.At(0, 15) != (color.RGBA{A: 255}) || img.At(0, 16) != (color.RGBA{255, 255, 255, 255}) {
		t.Fatal("unexpected pixels at strip boundary")
	}
	for _, pos := range []int{offsets, counts, 10 + 8} {
		bad := bytes.Clone(data)
		order.PutUint16(bad[pos:], 65535)
		if _, err := webPPixels(t.Context(), bad, nil); err == nil {
			t.Errorf("accepted corrupt field at %d", pos)
		}
	}
}

func TestDecodeTIFFGray(t *testing.T) {
	var b bytes.Buffer
	src := image.NewGray(image.Rect(0, 0, 2, 3))
	src.SetGray(1, 2, color.Gray{Y: 91})
	if err := tiff.Encode(&b, src, nil); err != nil {
		t.Fatal(err)
	}
	img, err := webPPixels(t.Context(), b.Bytes(), nil)
	if err != nil || img.At(1, 2) != src.At(1, 2) {
		t.Fatalf("gray TIFF roundtrip failed: %v", err)
	}
}

func TestDecodeTIFFTiledJPEG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 33, 17))
	for i := 3; i < len(src.Pix); i += 4 {
		src.Pix[i] = 255
	}
	data, err := goimgtools.FromImage(src).TIFF(goimgtools.TIFFOptions{Compression: goimgtools.TIFFJPEG, Tile: 16}).ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	got, err := webPPixels(t.Context(), data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != src.Bounds() || color.RGBAModel.Convert(got.At(32, 16)) != (color.RGBA{A: 255}) {
		t.Fatal("incomplete edge tile")
	}
}
