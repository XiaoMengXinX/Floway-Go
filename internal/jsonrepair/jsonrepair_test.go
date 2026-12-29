package jsonrepair_test

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonrepair"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, testvec.Handlers{
		"jsonrepair": func(c *testvec.Case) {
			got, err := jsonrepair.Repair(testvec.Arg[string](c, 0))
			c.Check(got, err)
		},
	})
}

// BenchmarkRepair reports the same throughput for both sizes of an input unless
// the time grows faster than its length.
func BenchmarkRepair(b *testing.B) {
	for name, unit := range map[string]string{
		"objects":  `{a:'b', "c": [1 2,], d: None}` + "\n",
		"quotes":   ` say "hi" now`,
		"unquoted": "a b\u00a0c é ",
		"comments": "/* a */ // b\n",
		"missing":  `"a,`,
	} {
		for _, size := range []struct {
			name  string
			count int
		}{{"small", 1000}, {"large", 100000}} {
			b.Run(name+"/"+size.name, func(b *testing.B) {
				text := `["` + strings.Repeat(unit, size.count)
				if name != "quotes" {
					text = "[" + text[2:]
				}
				b.SetBytes(int64(len(text)))
				for b.Loop() {
					if _, err := jsonrepair.Repair(text); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
