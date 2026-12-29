package httpx

import (
	"golang.org/x/net/http2/hpack"
)

// hpackEncoder compresses header blocks. RFC 7541 leaves the representation of a
// field to the encoder; this one makes the same choices as nghttp2, the library
// in Node.js, so that requests are the same byte for byte.
type hpackEncoder struct {
	dynamic []HeaderLine // newest first
	size    int
	maxSize int

	resized  bool
	smallest int // table size since the last header block, if resized
}

const (
	defaultHPACKTableBytes = 4096
	hpackEntryOverhead     = 32
)

func newHPACKEncoder() *hpackEncoder { return &hpackEncoder{maxSize: defaultHPACKTableBytes} }

// setMaxSize applies the peer's SETTINGS_HEADER_TABLE_SIZE.
func (e *hpackEncoder) setMaxSize(size uint32) {
	next := int(min(size, defaultHPACKTableBytes))
	if !e.resized || next < e.smallest {
		e.smallest = next
	}
	e.maxSize, e.resized = next, true
	e.evict(0)
}

func (e *hpackEncoder) evict(room int) {
	for len(e.dynamic) > 0 && e.size+room > e.maxSize {
		oldest := e.dynamic[len(e.dynamic)-1]
		e.dynamic = e.dynamic[:len(e.dynamic)-1]
		e.size -= hpackEntrySize(oldest)
	}
}

func hpackEntrySize(field HeaderLine) int {
	return len(field.Name) + len(field.Value) + hpackEntryOverhead
}

func (e *hpackEncoder) encode(fields []HeaderLine) []byte {
	var block []byte
	if e.resized {
		if e.smallest < e.maxSize {
			block = appendHPACKInt(block, 0x20, 5, e.smallest)
		}
		block = appendHPACKInt(block, 0x20, 5, e.maxSize)
		e.resized = false
	}
	for _, field := range fields {
		block = e.appendField(block, field)
	}
	return block
}

func (e *hpackEncoder) appendField(block []byte, field HeaderLine) []byte {
	index, exact := e.find(field)
	if neverIndexed(field) {
		return appendHPACKLiteral(block, 0x10, 4, index, field)
	}
	if exact {
		return appendHPACKInt(block, 0x80, 7, index)
	}
	if !e.worthIndexing(field) {
		return appendHPACKLiteral(block, 0x00, 4, index, field)
	}
	block = appendHPACKLiteral(block, 0x40, 6, index, field)
	e.evict(hpackEntrySize(field))
	e.dynamic = append([]HeaderLine{field}, e.dynamic...)
	e.size += hpackEntrySize(field)
	return block
}

// neverIndexed reports whether intermediaries must not index a field either.
func neverIndexed(field HeaderLine) bool {
	return field.Name == "authorization" || field.Name == "cookie" && len(field.Value) < 20
}

func (e *hpackEncoder) worthIndexing(field HeaderLine) bool {
	switch field.Name {
	case ":path", "age", "content-length", "etag", "if-modified-since", "if-none-match", "location", "set-cookie":
		return false
	}
	return hpackEntrySize(field) <= e.maxSize*3/4
}

// find returns the index of an entry for field, or of one with the same name, or
// 0.
func (e *hpackEncoder) find(field HeaderLine) (index int, exact bool) {
	for i, entry := range hpackStaticTable {
		if entry.Name == field.Name {
			if entry.Value == field.Value {
				return i + 1, true
			}
			if index == 0 {
				index = i + 1
			}
		}
	}
	for i, entry := range e.dynamic {
		if entry.Name == field.Name {
			if entry.Value == field.Value {
				return len(hpackStaticTable) + i + 1, true
			}
			if index == 0 {
				index = len(hpackStaticTable) + i + 1
			}
		}
	}
	return index, false
}

func appendHPACKLiteral(block []byte, pattern byte, prefixBits, nameIndex int, field HeaderLine) []byte {
	block = appendHPACKInt(block, pattern, prefixBits, nameIndex)
	if nameIndex == 0 {
		block = appendHPACKString(block, field.Name)
	}
	return appendHPACKString(block, field.Value)
}

func appendHPACKString(block []byte, text string) []byte {
	if size := hpack.HuffmanEncodeLength(text); size < uint64(len(text)) {
		return hpack.AppendHuffmanString(appendHPACKInt(block, 0x80, 7, int(size)), text)
	}
	return append(appendHPACKInt(block, 0x00, 7, len(text)), text...)
}

func appendHPACKInt(block []byte, pattern byte, prefixBits, value int) []byte {
	limit := 1<<prefixBits - 1
	if value < limit {
		return append(block, pattern|byte(value))
	}
	block = append(block, pattern|byte(limit))
	for value -= limit; value >= 0x80; value >>= 7 {
		block = append(block, byte(value)|0x80)
	}
	return append(block, byte(value))
}

// hpackStaticTable is Appendix A of RFC 7541.
var hpackStaticTable = [61]HeaderLine{
	{":authority", ""}, {":method", "GET"}, {":method", "POST"}, {":path", "/"}, {":path", "/index.html"},
	{":scheme", "http"}, {":scheme", "https"},
	{":status", "200"}, {":status", "204"}, {":status", "206"}, {":status", "304"}, {":status", "400"}, {":status", "404"}, {":status", "500"},
	{"accept-charset", ""}, {"accept-encoding", "gzip, deflate"}, {"accept-language", ""}, {"accept-ranges", ""}, {"accept", ""},
	{"access-control-allow-origin", ""}, {"age", ""}, {"allow", ""}, {"authorization", ""}, {"cache-control", ""},
	{"content-disposition", ""}, {"content-encoding", ""}, {"content-language", ""}, {"content-length", ""}, {"content-location", ""},
	{"content-range", ""}, {"content-type", ""}, {"cookie", ""}, {"date", ""}, {"etag", ""}, {"expect", ""}, {"expires", ""},
	{"from", ""}, {"host", ""}, {"if-match", ""}, {"if-modified-since", ""}, {"if-none-match", ""}, {"if-range", ""},
	{"if-unmodified-since", ""}, {"last-modified", ""}, {"link", ""}, {"location", ""}, {"max-forwards", ""}, {"proxy-authenticate", ""},
	{"proxy-authorization", ""}, {"range", ""}, {"referer", ""}, {"refresh", ""}, {"retry-after", ""}, {"server", ""}, {"set-cookie", ""},
	{"strict-transport-security", ""}, {"transfer-encoding", ""}, {"user-agent", ""}, {"vary", ""}, {"via", ""}, {"www-authenticate", ""},
}
