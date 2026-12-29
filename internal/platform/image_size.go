package platform

import (
	"encoding/binary"
	"slices"
)

// DetectImageSize reads the size of an image from its header, without applying
// any orientation. It recognizes more formats than the image package and
// checks less of the content. ok is false for unknown or broken files.
func DetectImageSize(data []byte) (size ImageSize, ok bool) {
	format := findImageFormat(data)
	if format == nil {
		return ImageSize{}, false
	}
	r := &imageReader{data: data}
	size, ok = format.size(r)
	return size, ok && !r.failed
}

type imageFormat struct {
	// firstBytes lists the first bytes for which this format is tried before
	// all others.
	firstBytes string
	matches    func(r *imageReader) bool
	size       func(r *imageReader) (ImageSize, bool)
}

// imageFormats is ordered by precedence.
var imageFormats = []imageFormat{
	{"\x42", matchBMP, sizeBMP},
	{"\x00", matchIcon(2), sizeIcon},
	{"\x44", matchDDS, sizeDDS},
	{"\x47", matchGIF, sizeGIF},
	{"\x00", matchHEIF, sizeHEIF},
	{"\x69", matchICNS, sizeICNS},
	{"\x00", matchIcon(1), sizeIcon},
	{"\xFF", matchJ2C, sizeJ2C},
	{"\x00", matchJP2, sizeJP2},
	{"\xFF", matchJPEG, sizeJPEG},
	{"\x00", matchJXL, sizeJXL},
	{"\xFF", matchJXLStream, sizeJXLStream},
	{"\x49", matchJXR, sizeJXR},
	{"\xAB", matchKTX, sizeKTX},
	{"\x89", matchPNG, sizePNG},
	{"\x50", matchPNM, sizePNM},
	{"\x38", matchPSD, sizePSD},
	{"\x3C", matchSVG, sizeSVG},
	{"\x00", matchTGA, sizeTGA},
	{"\x49\x4D", matchTIFF, sizeTIFF},
	{"\x52", matchWebP, sizeWebP},
}

func findImageFormat(data []byte) *imageFormat {
	matches := func(format *imageFormat) bool {
		r := &imageReader{data: data}
		return format.matches(r) && !r.failed
	}
	if len(data) > 0 {
		for i := range imageFormats {
			format := &imageFormats[i]
			if slices.Contains([]byte(format.firstBytes), data[0]) && matches(format) {
				return format
			}
		}
	}
	for i := range imageFormats {
		if matches(&imageFormats[i]) {
			return &imageFormats[i]
		}
	}
	return nil
}

// imageReader reads numbers at absolute offsets. A read beyond the end yields
// zero and sets failed, which makes the image unreadable.
type imageReader struct {
	data   []byte
	failed bool
}

func (r *imageReader) bytes(at, n int) []byte {
	if at < 0 || at > len(r.data)-n {
		r.failed = true
		return make([]byte, n)
	}
	return r.data[at : at+n]
}

func (r *imageReader) u8(at int) int    { return int(r.bytes(at, 1)[0]) }
func (r *imageReader) u16le(at int) int { return int(binary.LittleEndian.Uint16(r.bytes(at, 2))) }
func (r *imageReader) u16be(at int) int { return int(binary.BigEndian.Uint16(r.bytes(at, 2))) }
func (r *imageReader) u32le(at int) int { return int(binary.LittleEndian.Uint32(r.bytes(at, 4))) }
func (r *imageReader) u32be(at int) int { return int(binary.BigEndian.Uint32(r.bytes(at, 4))) }

func (r *imageReader) u24le(at int) int {
	b := r.bytes(at, 3)
	return int(b[0]) | int(b[1])<<8 | int(b[2])<<16
}

// has reports whether text is at the given offset. Unlike a number, it may be
// missing.
func (r *imageReader) has(at int, text string) bool {
	return at >= 0 && at <= len(r.data)-len(text) && string(r.data[at:at+len(text)]) == text
}

func pixels(width, height int) (ImageSize, bool) {
	return ImageSize{float64(width), float64(height)}, true
}

// largest returns the first size with the largest area.
func largest(sizes []ImageSize) (ImageSize, bool) {
	if len(sizes) == 0 {
		return ImageSize{}, false
	}
	return slices.MaxFunc(sizes, func(a, b ImageSize) int {
		if a.Width*a.Height > b.Width*b.Height {
			return 1
		} else if a.Width*a.Height < b.Width*b.Height {
			return -1
		}
		return 0
	}), true
}

func matchBMP(r *imageReader) bool { return r.has(0, "BM") }

func sizeBMP(r *imageReader) (ImageSize, bool) {
	height := int(int32(r.u32le(22)))
	return pixels(r.u32le(18), max(height, -height))
}

func matchDDS(r *imageReader) bool { return r.has(0, "DDS ") }

func sizeDDS(r *imageReader) (ImageSize, bool) { return pixels(r.u32le(16), r.u32le(12)) }

func matchGIF(r *imageReader) bool { return r.has(0, "GIF87a") || r.has(0, "GIF89a") }

func sizeGIF(r *imageReader) (ImageSize, bool) { return pixels(r.u16le(6), r.u16le(8)) }

func matchJ2C(r *imageReader) bool { return r.has(0, "\xFF\x4F\xFF\x51") }

func sizeJ2C(r *imageReader) (ImageSize, bool) { return pixels(r.u32be(8), r.u32be(12)) }

func matchKTX(r *imageReader) bool { return r.has(1, "KTX 11") || r.has(1, "KTX 20") }

func sizeKTX(r *imageReader) (ImageSize, bool) {
	at := 20
	if r.has(5, "1") {
		at = 36
	}
	return pixels(r.u32le(at), r.u32le(at+4))
}

func matchPSD(r *imageReader) bool { return r.has(0, "8BPS") }

func sizePSD(r *imageReader) (ImageSize, bool) { return pixels(r.u32be(18), r.u32be(14)) }

func matchPNG(r *imageReader) bool { return r.has(1, "PNG\r\n\x1A\n") }

func sizePNG(r *imageReader) (ImageSize, bool) {
	switch {
	case r.has(12, "IHDR"):
		return pixels(r.u32be(16), r.u32be(20))
	case r.has(12, "CgBI") && r.has(28, "IHDR"): // written by Xcode
		return pixels(r.u32be(32), r.u32be(36))
	}
	return ImageSize{}, false
}

func matchTGA(r *imageReader) bool {
	mapType, imageType := r.u8(1), r.u8(2)
	if mapType > 1 || !slices.Contains([]int{1, 2, 3, 9, 10, 11}, imageType) ||
		!slices.Contains([]int{8, 15, 16, 24, 32}, r.u8(16)) {
		return false
	}
	if imageType == 1 || imageType == 9 {
		return mapType == 1
	}
	return mapType == 0 && r.u16le(3) == 0 && r.u16le(5) == 0 && r.u8(7) == 0
}

func sizeTGA(r *imageReader) (ImageSize, bool) { return pixels(r.u16le(12), r.u16le(14)) }

// matchIcon recognizes ICO (kind 1) and CUR (kind 2).
func matchIcon(kind int) func(r *imageReader) bool {
	return func(r *imageReader) bool { return r.u16le(0) == 0 && r.u16le(4) != 0 && r.u16le(2) == kind }
}

func sizeIcon(r *imageReader) (ImageSize, bool) {
	edge := func(at int) float64 {
		if n := r.u8(at); n != 0 {
			return float64(n)
		}
		return 256
	}
	var sizes []ImageSize
	for i := range r.u16le(4) {
		at := 6 + 16*i
		r.bytes(at, 16)
		sizes = append(sizes, ImageSize{edge(at), edge(at + 1)})
	}
	return largest(sizes)
}

var icnsEdges = map[string]float64{
	"icm#": 16, "icm4": 16, "icm8": 16, "ic04": 16, "ics#": 16, "ics4": 16, "ics8": 16, "is32": 16, "s8mk": 16, "icp4": 16,
	"ICON": 32, "ICN#": 32, "ic05": 32, "icl4": 32, "icl8": 32, "il32": 32, "l8mk": 32, "icp5": 32, "ic11": 32, "ic12": 32,
	"ich#": 48, "ich4": 48, "ich8": 48, "ih32": 48, "h8mk": 48,
	"icp6": 64,
	"it32": 128, "t8mk": 128, "ic07": 128,
	"ic08": 256, "ic13": 256,
	"ic09": 512, "ic14": 512,
	"ic10": 1024,
}

func matchICNS(r *imageReader) bool { return r.has(0, "icns") }

func sizeICNS(r *imageReader) (ImageSize, bool) {
	var sizes []ImageSize
	for at, end := 8, min(r.u32be(4), len(r.data)); at < end; {
		edge, known := icnsEdges[string(r.bytes(at, 4))]
		length := r.u32be(at + 4)
		if !known || length < 8 {
			return ImageSize{}, false
		}
		sizes = append(sizes, ImageSize{edge, edge})
		at += length
	}
	return largest(sizes)
}

func matchJPEG(r *imageReader) bool { return r.has(0, "\xFF\xD8") }

func isFrameMarker(marker int) bool { return marker >= 0xC0 && marker <= 0xC2 }

func sizeJPEG(r *imageReader) (ImageSize, bool) {
	if len(r.data) >= 10 && r.u8(2) == 0xFF && isFrameMarker(r.u8(3)) {
		return pixels(r.u16be(9), r.u16be(7))
	}
	for at := 4; at < len(r.data) && !r.failed; {
		length := r.u16be(at)
		next := at + length
		if next+9 > len(r.data) {
			break
		}
		if r.u8(next) != 0xFF {
			at++
			continue
		}
		if r.has(at+2, "Exif") && length-2 < 8 {
			break // too short for the data that says where the tags are
		}
		if isFrameMarker(r.u8(next + 1)) {
			return pixels(r.u16be(next+7), r.u16be(next+5))
		}
		at = next + 2
	}
	return ImageSize{}, false
}

func matchWebP(r *imageReader) bool { return r.has(0, "RIFF") && r.has(8, "WEBPVP8") }

func sizeWebP(r *imageReader) (ImageSize, bool) {
	switch {
	case r.has(15, "X") && r.u8(20)&0xC1 == 0:
		return pixels(1+r.u24le(24), 1+r.u24le(27))
	case r.has(15, " ") && r.u8(20) != 0x2F:
		return pixels(r.u16le(26)&0x3FFF, r.u16le(28)&0x3FFF)
	case r.has(15, "L") && !r.has(23, "\x9D\x01\x2A"):
		b := r.bytes(21, 4)
		return pixels(
			1+(int(b[1]&0x3F)<<8|int(b[0])),
			1+(int(b[3]&0x0F)<<10|int(b[2])<<2|int(b[1]&0xC0)>>6),
		)
	}
	return ImageSize{}, false
}

func matchTIFF(r *imageReader) bool {
	return r.has(0, "II*\x00") || r.has(0, "MM\x00*") || r.has(0, "II+\x00") || r.has(0, "MM\x00+")
}

func sizeTIFF(r *imageReader) (ImageSize, bool) {
	var order binary.ByteOrder = binary.LittleEndian
	if r.has(0, "MM") {
		order = binary.BigEndian
	}
	u16 := func(at int) int { return int(order.Uint16(r.bytes(at, 2))) }
	u32 := func(at int) uint64 { return uint64(order.Uint32(r.bytes(at, 4))) }
	u64 := func(at int) uint64 { return order.Uint64(r.bytes(at, 8)) }

	const shortType, longType, long8Type = 3, 4, 16
	big := u16(2) == 43
	directory, start, entrySize, valueAt, count := u32, 2, 12, 8, u32
	directoryAt := 4
	if big {
		if u16(4) != 8 || u16(6) != 0 {
			return ImageSize{}, false
		}
		directory, start, entrySize, valueAt, count, directoryAt = u64, 8, 20, 12, u64, 8
	}
	offset := directory(directoryAt)
	if offset > uint64(len(r.data)) {
		return ImageSize{}, false
	}
	var width, height uint64
	for at := int(offset) + start; at+entrySize < len(r.data); at += entrySize {
		tag := u16(at)
		if tag == 0 {
			break
		}
		if count(at+4) != 1 {
			continue
		}
		var value uint64
		switch kind := u16(at + 2); {
		case kind == shortType:
			value = uint64(u16(at + valueAt))
		case kind == longType:
			value = u32(at + valueAt)
		case kind == long8Type && big:
			if value = u64(at + valueAt); value > 1<<53-1 {
				return ImageSize{}, false
			}
		default:
			continue
		}
		switch tag {
		case 256:
			width = value
		case 257:
			height = value
		}
	}
	return ImageSize{float64(width), float64(height)}, width != 0 && height != 0
}

func matchJXR(r *imageReader) bool { return r.has(0, "II\xBC\x01") }

func sizeJXR(r *imageReader) (ImageSize, bool) {
	var width, height int
	directory := r.u32le(4)
	for i := range r.u16le(directory) {
		at := directory + 2 + 12*i
		switch r.u16le(at) {
		case 0xBC80:
			width = r.u32le(at + 8)
		case 0xBC81:
			height = r.u32le(at + 8)
		}
	}
	return pixels(width, height)
}
