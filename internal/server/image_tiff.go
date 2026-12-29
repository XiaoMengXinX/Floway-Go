package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"

	"github.com/whhhh1500/goimgtools"
	"golang.org/x/image/tiff"
)

const (
	tiffWidth           = 256
	tiffHeight          = 257
	tiffCompression     = 259
	tiffPhotometric     = 262
	tiffStripOffsets    = 273
	tiffRowsPerStrip    = 278
	tiffStripByteCounts = 279
	tiffPlanarConfig    = 284
	tiffJPEGTables      = 347
)

type jpegTIFF struct {
	order   binary.ByteOrder
	data    []byte
	entries map[uint16][]byte
}

func jpegTIFFDirectory(data []byte) (jpegTIFF, bool) {
	d := jpegTIFF{data: data}
	if len(data) < 8 {
		return d, false
	}
	switch string(data[:4]) {
	case "II*\x00":
		d.order = binary.LittleEndian
	case "MM\x00*":
		d.order = binary.BigEndian
	default:
		return d, false
	}
	pos := uint64(d.order.Uint32(data[4:]))
	if pos+2 > uint64(len(data)) {
		return d, false
	}
	n := d.order.Uint16(data[pos:])
	pos += 2
	if pos+12*uint64(n) > uint64(len(data)) {
		return d, false
	}
	d.entries = make(map[uint16][]byte)
	for range n {
		tag := d.order.Uint16(data[pos:])
		switch tag {
		case tiffWidth, tiffHeight, tiffCompression, tiffPhotometric,
			tiffStripOffsets, tiffRowsPerStrip, tiffStripByteCounts, tiffPlanarConfig, tiffJPEGTables:
			d.entries[tag] = data[pos+2 : pos+12]
		}
		pos += 12
	}
	return d, d.entries[tiffStripOffsets] != nil && d.entries[tiffStripByteCounts] != nil && d.scalar(tiffCompression) == 7 && d.scalar(tiffPhotometric) == 6
}

const invalidJPEGStrip = tiff.FormatError("invalid JPEG strip")

// TIFF stores values of up to four bytes directly in the directory entry.
func (d jpegTIFF) field(tag uint16, count uint64) ([]byte, int) {
	e := d.entries[tag]
	if e == nil || uint64(d.order.Uint32(e[2:])) != count {
		return nil, 0
	}
	size := 0
	switch d.order.Uint16(e) {
	case 3:
		size = 2
	case 4:
		size = 4
	case 7:
		if tag == tiffJPEGTables {
			size = 1
		}
	}
	length := count * uint64(size)
	if length <= 4 {
		return e[6 : 6+length], size
	}
	offset := uint64(d.order.Uint32(e[6:]))
	if offset+length > uint64(len(d.data)) {
		return nil, 0
	}
	return d.data[offset : offset+length], size
}

func (d jpegTIFF) number(b []byte) uint64 {
	switch len(b) {
	case 2:
		return uint64(d.order.Uint16(b))
	case 4:
		return uint64(d.order.Uint32(b))
	}
	return 0
}

func (d jpegTIFF) scalar(tag uint16) uint64 {
	b, _ := d.field(tag, 1)
	return d.number(b)
}

func (d jpegTIFF) config() (image.Config, error) {
	w, h := int(d.scalar(tiffWidth)), int(d.scalar(tiffHeight))
	if w <= 0 || h <= 0 || (d.entries[tiffPlanarConfig] != nil && d.scalar(tiffPlanarConfig) != 1) {
		return image.Config{}, invalidJPEGStrip
	}
	return image.Config{ColorModel: color.RGBAModel, Width: w, Height: h}, nil
}

func (d jpegTIFF) decode(ctx context.Context) (image.Image, error) {
	cfg, err := d.config()
	if err != nil {
		return nil, err
	}
	rows := cfg.Height
	if d.entries[tiffRowsPerStrip] != nil {
		rows = int(min(d.scalar(tiffRowsPerStrip), uint64(rows)))
		if rows == 0 {
			return nil, invalidJPEGStrip
		}
	}
	n := uint64((cfg.Height-1)/rows + 1)
	offsets, offsetSize := d.field(tiffStripOffsets, n)
	counts, countSize := d.field(tiffStripByteCounts, n)
	if offsetSize == 0 || countSize == 0 {
		return nil, invalidJPEGStrip
	}
	var tables []byte
	if e := d.entries[tiffJPEGTables]; e != nil {
		var size int
		tables, size = d.field(tiffJPEGTables, uint64(d.order.Uint32(e[2:])))
		if size != 1 || !jpegStream(tables) {
			return nil, invalidJPEGStrip
		}
	}
	var dst *image.RGBA
	for y := 0; y < cfg.Height; y += rows {
		start := d.number(offsets[:offsetSize])
		end := start + d.number(counts[:countSize])
		offsets, counts = offsets[offsetSize:], counts[countSize:]
		if end > uint64(len(d.data)) || !jpegStream(d.data[start:end]) {
			return nil, invalidJPEGStrip
		}
		strip := d.data[start:end]
		reader := func() io.Reader {
			if tables == nil {
				return bytes.NewReader(strip)
			}
			// Join abbreviated streams at the tables' EOI and the strip's SOI.
			return io.MultiReader(bytes.NewReader(tables[:len(tables)-2]), bytes.NewReader(strip[2:]))
		}
		h := min(rows, cfg.Height-y)
		c, err := jpeg.DecodeConfig(reader())
		if err != nil || c.ColorModel != color.YCbCrModel || c.Width != cfg.Width || c.Height != h {
			return nil, invalidJPEGStrip
		}
		src, err := goimgtools.FromReader(reader()).WithContext(ctx).MemoryLimit(goimgtools.DefaultMemoryLimit + 4*int64(h)*int64(cfg.Width)).ToImage()
		if err != nil {
			return nil, err
		}
		if dst == nil {
			dst = image.NewRGBA(image.Rect(0, 0, cfg.Width, cfg.Height))
		}
		draw.Draw(dst, image.Rect(0, y, cfg.Width, y+h), src, image.Point{}, draw.Src)
	}
	return dst, nil
}

func jpegStream(b []byte) bool {
	return len(b) >= 4 && string(b[:2]) == "\xff\xd8" && string(b[len(b)-2:]) == "\xff\xd9"
}
