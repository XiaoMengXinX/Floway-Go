// Package cptest runs control-plane golden vectors with an isolated SQLite database.
package cptest

import (
	"fmt"
	"time"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// Markers extends testvec for long text and SQLite timestamps.
var Markers = testvec.Markers{
	"$error": func(d *testvec.Decoder, m *j.Object) (any, error) {
		raw, ok := m.Object("$error")
		if !ok {
			return nil, fmt.Errorf("want an error object")
		}
		if raw.Field("sqlite") == true && !raw.Has("name") {
			raw = raw.ShallowCopy()
			raw.Set("name", "Error")
		}
		return d.Error(raw)
	},
	"$digest": func(_ *testvec.Decoder, m *j.Object) (any, error) {
		digest, _ := m.Object("$digest")
		return textDigest{digest}, nil
	},
	"$now": func(_ *testvec.Decoder, m *j.Object) (any, error) { return sqlNow{}, nil },
}

type textDigest struct{ want *j.Object }

func (d textDigest) Match(got any) string {
	text, ok := got.(string)
	if !ok {
		return fmt.Sprintf("want text, got %T", got)
	}
	data := []byte(j.ToWellFormed(text))
	head, _ := j.CutUTF16(text, 80)
	return testvec.Diff(d.want, j.NewObject(
		j.M("utf16Length", j.Int(int64(j.UTF16Len(text)))), j.M("byteLength", j.Int(int64(len(data)))),
		j.M("sha256", platform.SHA256Hex(data)), j.M("head", head),
	))
}

type sqlNow struct{}

func (sqlNow) Match(got any) string {
	text, _ := got.(string)
	const layout = "2006-01-02T15:04:05.000Z"
	if t, err := time.Parse(layout, text); err != nil || t.Format(layout) != text {
		return fmt.Sprintf("invalid SQLite timestamp %q", text)
	}
	return ""
}
