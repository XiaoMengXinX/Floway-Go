package platform

import (
	"math"
	"slices"
)

// This file reads formats that consist of ISO base media boxes: a length and a
// name of four bytes each, followed by the content.

// findBox returns the offset of the first box with the given name among those
// that follow each other from start on, or -1.
func (r *imageReader) findBox(name string, start int) int {
	for at := start; at <= len(r.data)-4; {
		length := r.u32be(at)
		if length < 8 {
			at += 8
			continue
		}
		if len(r.data)-at < length {
			break
		}
		if r.has(at+4, name) {
			return at
		}
		at += length
	}
	return -1
}

// hasBrand reports whether the ftyp box names brand.
func (r *imageReader) hasBrand(brand string) bool {
	box := r.findBox("ftyp", 0)
	return box >= 0 && r.has(box+8, brand)
}

func matchJP2(r *imageReader) bool { return r.has(4, "jP  ") && r.hasBrand("jp2 ") }

func sizeJP2(r *imageReader) (ImageSize, bool) {
	header := r.findBox("jp2h", 0)
	if header < 0 {
		return ImageSize{}, false
	}
	box := r.findBox("ihdr", header+8)
	if box < 0 {
		return ImageSize{}, false
	}
	return pixels(r.u32be(box+12), r.u32be(box+8))
}

func matchJXL(r *imageReader) bool { return r.has(4, "JXL ") && r.hasBrand("jxl ") }

func sizeJXL(r *imageReader) (ImageSize, bool) {
	const enough = 16 // bytes of the codestream for its size
	if box := r.findBox("jxlc", 0); box >= 0 {
		return jxlStreamSize(r.data[box+8 : box+r.u32be(box)])
	}
	var stream []byte
	for box := r.findBox("jxlp", 0); box >= 0 && len(stream) < enough; {
		length := r.u32be(box)
		if length < 12 {
			return ImageSize{}, false
		}
		stream = append(stream, r.data[box+12:box+length]...)
		box = r.findBox("jxlp", box+length)
	}
	return jxlStreamSize(stream[:min(len(stream), enough)])
}

func matchJXLStream(r *imageReader) bool { return r.has(0, "\xFF\x0A") }

func sizeJXLStream(r *imageReader) (ImageSize, bool) { return jxlStreamSize(r.data) }

var (
	jxlSizeWidths = [4]int{9, 13, 18, 30}
	jxlRatios     = [8]float64{1: 1, 2: 1.2, 3: 4.0 / 3, 4: 1.5, 5: 16.0 / 9, 6: 5.0 / 4, 7: 2}
)

func jxlStreamSize(stream []byte) (ImageSize, bool) {
	position, ok := 16, true
	bits := func(n int) int {
		value := 0
		for i := range n {
			if position/8 >= len(stream) {
				ok = false
				return 0
			}
			value |= int(stream[position/8]>>(position%8)&1) << i
			position++
		}
		return value
	}
	small := bits(1) == 1
	edge := func() int {
		if small {
			return 8 * (1 + bits(5))
		}
		return 1 + bits(jxlSizeWidths[bits(2)])
	}
	height := edge()
	ratio := bits(3)
	if ratio == 0 {
		return ImageSize{float64(edge()), float64(height)}, ok
	}
	return ImageSize{math.Floor(float64(height) * jxlRatios[ratio]), float64(height)}, ok
}

var heifBrands = []string{"avif", "avis", "mif1", "msf1", "heic", "heix", "hevc", "hevx"}

func matchHEIF(r *imageReader) bool {
	if !r.has(4, "ftyp") {
		return false
	}
	box := r.findBox("ftyp", 0)
	return box >= 0 && slices.ContainsFunc(heifBrands, func(brand string) bool { return r.has(box+8, brand) })
}

// heifImage is an ispe property: the size of an image before cropping.
type heifImage struct {
	property int
	coded    ImageSize
	size     ImageSize
}

// heifClaps returns the offsets of the clap boxes between start and end.
func (r *imageReader) heifClaps(start, end int) []int {
	var claps []int
	for at := start; at+8 <= end; {
		length := r.u32be(at)
		if length < 8 || at+length > end {
			break
		}
		if r.has(at+4, "clap") {
			claps = append(claps, at)
		}
		at += length
	}
	return claps
}

// sizeHEIF returns the largest image of the file. An image may be cropped by a
// clap property, which either is associated with the same item or, without
// associations, follows the image.
func sizeHEIF(r *imageReader) (ImageSize, bool) {
	meta := r.findBox("meta", 0)
	if meta < 0 {
		return ImageSize{}, false
	}
	properties := r.findBox("iprp", meta+12)
	if properties < 0 {
		return ImageSize{}, false
	}
	container := r.findBox("ipco", properties+8)
	if container < 0 {
		return ImageSize{}, false
	}
	end := container + r.u32be(container)
	claps := r.heifClaps(container+8, end)

	var images []heifImage
	crops := map[int]int{} // offset by property
	for at, property := container+8, 1; at+8 <= end; property++ {
		length := r.u32be(at)
		if length < 8 || at+length > end {
			break
		}
		switch {
		case r.has(at+4, "ispe"):
			if length < 20 {
				return ImageSize{}, false
			}
			raw, _ := pixels(r.u32be(at+12), r.u32be(at+16))
			next := r.findBox("ispe", at+length)
			limit := end
			if next >= 0 && next < limit {
				limit = next
			}
			image := heifImage{property, raw, raw}
			for _, clap := range claps {
				if clap >= at+length && clap < limit {
					image.size = r.cropped(raw, clap)
					break
				}
			}
			images = append(images, image)
		case r.has(at+4, "clap"):
			crops[property] = at
		case r.has(at+4, "irot"), r.has(at+4, "imir"):
			r.u8(at + 8)
		}
		at += length
	}

	associations := r.heifAssociations(end, properties+r.u32be(properties))
	if primary := r.findBox("pitm", meta+12); primary >= 0 {
		// The primary item only matters for the orientation, but has to exist.
		if r.u8(primary+8) == 0 {
			r.u16be(primary + 12)
		} else {
			r.u32be(primary + 12)
		}
	}
	var sizes []ImageSize
	for _, image := range images {
		for _, item := range associations {
			if !slices.Contains(item.properties, image.property) {
				continue
			}
			image.size = image.coded
			for _, property := range item.properties {
				if crop, ok := crops[property]; ok {
					image.size = r.cropped(image.coded, crop)
					break
				}
			}
			break
		}
		sizes = append(sizes, image.size)
	}
	return largest(sizes)
}

// cropped applies the clap box at crop, unless it makes no sense.
func (r *imageReader) cropped(size ImageSize, crop int) ImageSize {
	if r.u32be(crop) < 40 {
		return size
	}
	edge := func(at int) float64 { return jsRound(float64(r.u32be(at)) / float64(r.u32be(at+4))) }
	width, height := edge(crop+8), edge(crop+16)
	// A denominator of zero makes these comparisons false.
	if width > 0 && width <= size.Width && height > 0 && height <= size.Height {
		return ImageSize{width, height}
	}
	return size
}

type heifItem struct {
	id         int
	properties []int
}

// heifAssociations reads the ipma box between start and end. An incomplete one
// counts as missing.
func (r *imageReader) heifAssociations(start, end int) []heifItem {
	box := r.findBox("ipma", start)
	if box < 0 || box+r.u32be(box) > end {
		return nil
	}
	wide := r.u8(box+11)&1 != 0
	var items []heifItem
	at := box + 16
	for range r.u32be(box + 12) {
		if at >= len(r.data) {
			break
		}
		if at+2 > len(r.data) {
			return nil
		}
		var item heifItem
		if wide {
			item.id = r.u32be(at)
			at += 4
		} else {
			item.id = r.u16be(at)
			at += 2
		}
		if at+1 > len(r.data) {
			return nil
		}
		count := r.u8(at)
		at++
		item.properties = []int{}
		for range count {
			if at >= len(r.data) {
				break
			}
			if wide {
				if at+2 > len(r.data) {
					return nil
				}
				item.properties = append(item.properties, r.u16be(at)&0x7FFF)
				at += 2
			} else {
				item.properties = append(item.properties, r.u8(at)&0x7F)
				at++
			}
		}
		if known := slices.IndexFunc(items, func(other heifItem) bool { return other.id == item.id }); known >= 0 {
			items[known] = item
		} else {
			items = append(items, item)
		}
	}
	return items
}
