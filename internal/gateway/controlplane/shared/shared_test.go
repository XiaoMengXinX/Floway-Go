package shared_test

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	testvec.Run(t, testvec.Handlers{
		"constants": func(c *testvec.Case) { c.Check(shared.PasswordHashScheme, nil) },
		"hashPassword": func(c *testvec.Case) {
			salt := testvec.Field[*jsonx.Array](c, "random").At(0).(string)
			c.Check(shared.HashPassword(testvec.Arg[string](c, 0), func(buf []byte) error {
				if len(buf)*2 != len(salt) {
					c.Fatalf("salt length %d", len(buf))
				}
				_, err := hex.Decode(buf, []byte(salt))
				return err
			}))
		},
		"verifyPassword": func(c *testvec.Case) {
			c.Check(shared.VerifyPassword(testvec.Arg[string](c, 0), testvec.Arg[string](c, 1)))
		},
		"generateApiKeyToken": func(c *testvec.Case) {
			if !regexp.MustCompile(testvec.Field[string](c, "pattern")).MatchString(shared.GenerateAPIKeyToken()) {
				c.Error("unexpected token format")
			}
		},
		"nextSortOrder": sortOrder, "sortSpecial": sortOrder,
		"fieldValidators": func(c *testvec.Case) {
			if c.Field("symbol") == "isRecord" {
				c.Check(shared.IsRecord(c.Arg(0)), nil)
				return
			}
			c.Check(shared.NonEmptyStringField(c.Arg(0), testvec.Arg[string](c, 1), func(field, expected string) error { return fmt.Errorf("%s must be %s", field, expected) }))
		},
		"upstreamIds": upstreamIDs,
	})
}

func sortOrder(c *testvec.Case) {
	var values []float64
	for _, v := range testvec.Arg[*jsonx.Array](c, 0).All() {
		n, _ := v.(*jsonx.Object).Number("sortOrder")
		values = append(values, n.Float64())
	}
	c.Check(shared.NextSortOrder(values), nil)
}

func upstreamIDs(c *testvec.Case) {
	if c.Field("symbol") == "parseUpstreamIdsValue" {
		ids, err := shared.ParseUpstreamIDsValue(c.Arg(0))
		out := jsonx.NewObject(jsonx.M("ok", err == nil))
		if err != nil {
			out.Set("error", err.Error())
		} else if ids == nil {
			out.Set("value", nil)
		} else {
			out.Set("value", testvec.Normalize(ids))
		}
		c.Check(out, nil)
		return
	}
	var input []string
	if a, ok := c.Arg(0).(*jsonx.Array); ok {
		input = make([]string, a.Len())
		for i, id := range a.All() {
			input[i] = id.(string)
		}
	}
	known := map[string]bool{}
	for _, id := range testvec.Arg[*testvec.Set](c, 1).Items {
		known[id.(string)] = true
	}
	if c.Field("symbol") == "unknownUpstreamIdsError" {
		if message := shared.UnknownUpstreamIDsError(input, known); message != "" {
			c.Check(message, nil)
		} else {
			c.Check(nil, nil)
		}
	} else if out := shared.PruneUnknownUpstreamIDs(input, known); out != nil {
		c.Check(out, nil)
	} else {
		c.Check(nil, nil)
	}
}

func TestConcurrentDummyHash(t *testing.T) {
	t.Parallel()
	var hashes [8]string
	var group sync.WaitGroup
	for i := range hashes {
		group.Go(func() {
			hash, err := shared.DummyPasswordHash()
			if err != nil {
				t.Error(err)
			}
			hashes[i] = hash
		})
	}
	group.Wait()
	for _, hash := range hashes {
		if hash != hashes[0] {
			t.Fatal("different hashes for concurrent calls")
		}
	}
	if ok, err := shared.VerifyPassword("", hashes[0]); err != nil || !ok {
		t.Fatalf("empty password verification: %v, %v", ok, err)
	}
}
