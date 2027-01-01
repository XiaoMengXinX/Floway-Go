package host

import (
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"golang.org/x/text/encoding/japanese"
)

type jisMode byte

const (
	jisASCII jisMode = iota
	jisRoman
	jisKatakana
	jisDouble
	jisInvalid
)

type jisState struct {
	mode    jisMode
	shifted bool
	pending []byte
}

// Node recognizes designations for other ISO-2022 sets as a single error.
// An unknown escape consumes only ESC and replays the following bytes.
func jisEscape(src []byte, eof bool) (jisMode, int) {
	for i := 1; i < len(src); i++ {
		switch string(src[1 : i+1]) {
		case "(B":
			return jisASCII, i + 1
		case "(J", "(H":
			return jisRoman, i + 1
		case "(I":
			return jisKatakana, i + 1
		case "$B", "$@", "&@":
			return jisDouble, i + 1
		case "(", "$", "$(", "$)", "$*", "$+", "%", "%/", "&", ".":
			continue
		case "O", "$A", "%B", ".A", ".F", "$*H":
			return jisInvalid, i + 1
		}
		var finals string
		switch string(src[1:i]) {
		case "(":
			finals = "@ACDEFGKR"
		case "$(":
			finals = "@ABCDEGHIJKLM"
		case "$)":
			finals = "ACEG"
		case "$+":
			finals = "IJKLM"
		case "%/":
			finals = "@ACDEF"
		}
		if strings.IndexByte(finals, src[i]) >= 0 {
			return jisInvalid, i + 1
		}
		return jisInvalid, 1
	}
	if eof {
		return jisInvalid, len(src)
	}
	return jisInvalid, 0
}

func jisGraphic(b byte) bool { return b >= 0x21 && b <= 0x7e }

func decodeISO2022JP(a []any, src []byte) (any, error) {
	stream := a[3] == true
	state := &jisState{}
	if len(a) > 4 {
		state = a[4].(goHandle).value.(*jisState)
	}
	// Node reserves two UTF-16 units per new byte while streaming. Replaying
	// a malformed escape from a prior chunk can exhaust this space.
	inputLen := len(src)
	if len(state.pending) > 0 {
		src = append(state.pending, src...)
		state.pending = nil
	}
	invalid := func() (any, error) {
		// Only bytes buffered before this call survive an error.
		if len(src) > inputLen {
			state.pending = append([]byte(nil), src[:len(src)-inputLen]...)
		}
		return nil, jsonx.TypeErrorf("The encoded data was not valid for encoding iso-2022-jp")
	}
	var text strings.Builder
	text.Grow(len(src))
	// EUC-JP shares the JIS X 0208 rows with the high bits set.
	rows := japanese.EUCJP.NewDecoder()
	var pair [2]byte
	var dst [utf8.UTFMax]byte
decode:
	for written := 0; len(src) > 0; {
		if stream && written == 2*inputLen {
			if inputLen == 0 && (src[0] == 0x1b || state.mode == jisDouble && len(src) == 1) {
				break
			}
			return invalid()
		}
		b := src[0]
		size := 1
		r := utf8.RuneError
		switch {
		case b == 0x1b:
			mode, n := jisEscape(src, !stream)
			if n == 0 {
				break decode
			}
			size = n
			if mode != jisInvalid {
				state.mode = mode
				if !state.shifted {
					state.shifted = true
					src = src[n:]
					continue
				}
			}
		case b == 0x0e || b == 0x0f:
			// SO and SI are illegal in every mode.
		case b == '\r' || b == '\n':
			if state.mode != jisRoman {
				state.mode = jisASCII
			}
			r = rune(b)
		case state.mode == jisDouble:
			if len(src) == 1 && stream {
				break decode
			}
			if len(src) > 1 {
				trail := src[1]
				if jisGraphic(b) && jisGraphic(trail) {
					pair = [2]byte{b | 0x80, trail | 0x80}
					n, _, err := rows.Transform(dst[:], pair[:], true)
					if err != nil {
						return nil, err
					}
					r, _ = utf8.DecodeRune(dst[:n])
					size = 2
				} else if !jisGraphic(trail) && trail != 0x1b && trail != 0x0e && trail != 0x0f {
					size = 2
				}
			}
		case state.mode == jisKatakana:
			if b >= 0x21 && b <= 0x5f {
				r = 0xff61 + rune(b-0x21)
			}
		case state.mode == jisRoman && b == 0x5c:
			r = '¥'
		case state.mode == jisRoman && b == 0x7e:
			r = '‾'
		case b < 0x80:
			r = rune(b)
		}
		state.shifted = false

		src = src[size:]
		if r == utf8.RuneError && a[1] == true {
			return invalid()
		}
		text.WriteRune(r)
		written++
	}
	if len(src) > 0 {
		state.pending = append([]byte(nil), src...)
	}
	return object("text", text.String(), "tail", []byte{}), nil
}
