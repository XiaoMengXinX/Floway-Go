package runtime

import (
	"bytes"
	"compress/flate"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"modernc.org/quickjs"
)

var invalidZIP = errors.New("invalid zip data")

type zipData []byte

func (z zipData) u16(i int) int { return int(binary.LittleEndian.Uint16(z[i:])) }
func (z zipData) u32(i int) int { return int(binary.LittleEndian.Uint32(z[i:])) }
func (z zipData) u64(i int) int { return int(binary.LittleEndian.Uint64(z[i:])) }

func (z zipData) directory() (count, offset int, err error) {
	for i := len(z) - 22; i >= 0 && len(z)-i <= 65558; i-- {
		if z.u32(i) != 0x06054b50 {
			continue
		}
		if i >= 20 && z.u32(i-20) == 0x07064b50 {
			at := z.u64(i - 12)
			if at >= 0 && at <= len(z)-56 && z.u32(at) == 0x06064b50 {
				return z.u64(at + 32), z.u64(at + 48), nil
			}
		}
		return z.u16(i + 8), z.u32(i + 16), nil
	}
	return 0, 0, invalidZIP
}

func (extra zipData) zip64(fields ...*int) error {
	for len(extra) >= 4 {
		size := extra.u16(2)
		if size > len(extra)-4 {
			return invalidZIP
		}
		if extra.u16(0) == 1 {
			data := extra[4 : 4+size]
			for _, field := range fields {
				if *field == 0xffffffff {
					if len(data) < 8 {
						return invalidZIP
					}
					*field = data.u64(0)
					data = data[8:]
				}
			}
			return nil
		}
		extra = extra[4+size:]
	}
	return invalidZIP
}

// Central directory sizes and names take precedence. The local header is used
// only to find the payload, even when its signature or checksum is wrong.
func (z zipData) readDirectory() (*jsonx.Object, error) {
	count, off, err := z.directory()
	if err != nil || count < 0 {
		return nil, invalidZIP
	}
	entries := jsonx.NewObject()
	for range count {
		if off < 0 || off > len(z)-46 {
			return nil, invalidZIP
		}
		h := z[off:]
		method, compressed, size, local := h.u16(10), h.u32(20), h.u32(24), h.u32(42)
		endName := 46 + h.u16(28)
		endExtra := endName + h.u16(30)
		off += endExtra + h.u16(32)
		if off > len(z) {
			return nil, invalidZIP
		}
		if compressed == 0xffffffff || size == 0xffffffff || local == 0xffffffff {
			if err := h[endName:endExtra].zip64(&size, &compressed, &local); err != nil {
				return nil, err
			}
		}
		if local < 0 || local > len(z)-30 || size < 0 || compressed < 0 {
			return nil, invalidZIP
		}
		start := local + 30 + z.u16(local+26) + z.u16(local+28)
		if compressed > len(z)-start || method == 8 && size > 1032*compressed {
			return nil, invalidZIP
		}
		name := string(h[46:endName])
		if h.u16(8)&0x800 == 0 {
			var b strings.Builder
			for _, c := range h[46:endName] {
				b.WriteRune(rune(c))
			}
			name = b.String()
		} else {
			name = strings.TrimPrefix(string([]rune(name)), "\ufeff")
		}
		data := z[start : start+compressed]
		var contents []byte
		switch method {
		case 0:
			contents = bytes.Clone(data)
		case 8:
			contents, err = inflate(data, size)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown compression type %d", method)
		}
		entries.Set(name, contents)
	}
	return entries, nil
}

func inflate(data []byte, size int) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(data))
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(r, int64(size)))
	if err == nil {
		_, err = io.Copy(io.Discard, r)
	}
	if err != nil {
		return inflateMalformed(data, size)
	}
	return out, nil
}

//go:embed third_party/fflate-0.8.4/umd/index.js
var fflate string

// flate groups malformed blocks under CorruptInputError. For rejected
// streams use the SDK codec's more specific errors and partial-output rules.
func inflateMalformed(data []byte, size int) ([]byte, error) {
	vm, err := quickjs.NewVM()
	if err != nil {
		return nil, err
	}
	defer vm.Close()
	_, err = vm.Eval(fflate+"\n"+`
function inflateMalformed(bytes, size) {
  try {
    const input = Uint8Array.from(bytes, c => c.charCodeAt(0));
    const result = fflate.inflateSync(input, {out: new Uint8Array(size)});
    let text = "";
    for (let i = 0; i < result.length; i += 8192)
      text += String.fromCharCode(...result.subarray(i, i + 8192));
    return "+" + text;
  } catch (err) {
    return "-" + err.message;
  }
}`, quickjs.EvalGlobal)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, v := range data {
		b.WriteRune(rune(v))
	}
	v, err := vm.Call("inflateMalformed", b.String(), size)
	if err != nil {
		return nil, err
	}
	text := v.(string)
	if text[0] == '-' {
		return nil, errors.New(text[1:])
	}
	out := make([]byte, 0, len(text)-1)
	for _, r := range text[1:] {
		out = append(out, byte(r))
	}
	return out, nil
}

// UnpackPluginArchiveEntries returns an ordered collection of byte slices.
func UnpackPluginArchiveEntries(data []byte) (*jsonx.Object, error) {
	all, err := zipData(data).readDirectory()
	if err != nil {
		return nil, fmt.Errorf("Invalid plugin ZIP archive: %w", err)
	}
	files := jsonx.NewObject()
	for path, v := range all.All() {
		name, isDir := strings.CutSuffix(path, "/")
		if !shared.IsValidPluginArchivePath(name) || isDir && len(v.([]byte)) != 0 {
			return nil, fmt.Errorf("Invalid archive entry path: \"%s\"", path)
		}
		if !isDir {
			files.Set(path, v)
		}
	}
	return files, nil
}
