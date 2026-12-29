package shared

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

// JoinText applies Array.join("") coercion without materializing blobs.
func JoinText(parts ...jsonx.Value) (jsonx.Value, error) {
	values := make([]jsonx.Value, 0, len(parts))
	for _, v := range parts {
		if v == nil || v == jsonx.Undefined {
			continue
		}
		if !jsonx.IsText(v) {
			s, err := common.ToString(v)
			if err != nil {
				return nil, err
			}
			v = s
		}
		values = append(values, v)
	}
	return jsonx.ConcatText(values...), nil
}

// IsTextNonEmpty also accepts unvalidated wire values that expose chunks.
func IsTextNonEmpty(text jsonx.Value) (bool, error) {
	if jsonx.IsText(text) {
		return jsonx.IsTextNonEmpty(text), nil
	}
	value, err := common.ReadableObject(text, "chunks")
	if err != nil {
		return false, err
	}
	chunks, ok := value.Array("chunks")
	if !ok {
		if _, err = common.ReadableObject(value.Field("chunks"), "some"); err != nil {
			return false, err
		}
		return false, jsonx.TypeErrorf("value.chunks.some is not a function")
	}
	for _, v := range chunks.All() {
		chunk, err := common.ReadableObject(v, "kind")
		if err != nil {
			return false, err
		}
		var length jsonx.Value
		if chunk.Field("kind") == "inline" {
			switch s := chunk.Field("text").(type) {
			case string:
				if s != "" {
					return true, nil
				}
			case *jsonx.Array:
				if s.Len() > 0 {
					return true, nil
				}
			default:
				o, err := common.ReadableObject(s, "length")
				if err != nil {
					return false, err
				}
				length = o.Field("length")
			}
		} else {
			blob, err := common.ReadableObject(chunk.Field("blob"), "textByteLength")
			if err != nil {
				return false, err
			}
			length = blob.Field("textByteLength")
		}
		if zodx.ToNumber(length) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// CopyStop copies an iterable stop sequence setting.
func CopyStop(value jsonx.Value, name string) (*jsonx.Array, error) {
	if stop, ok := value.(*jsonx.Array); ok {
		return stop.ShallowCopy(), nil
	}
	if text, ok := value.(string); ok {
		return jsonx.SpreadString(text), nil
	}
	return nil, jsonx.TypeErrorf("%s is not iterable", name)
}
