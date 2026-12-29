package server

import "encoding/binary"

// Only an EOI after the first scan header can end the main image. APP
// segments may contain JPEG thumbnails with their own EOI.
func jpegScan(data []byte) []byte {
	for b := data[2:]; len(b) >= 4 && b[0] == 0xff; {
		if b[1] == 0xff {
			b = b[1:]
			continue
		}
		size := int(binary.BigEndian.Uint16(b[2:]))
		if size < 2 || size > len(b)-2 {
			break
		}
		if b[1] == 0xda {
			return b[2+size:]
		}
		b = b[2+size:]
	}
	return nil
}
