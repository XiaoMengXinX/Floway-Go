package jsonx_test

import (
	"errors"
	"io"
	"math/big"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func checkEncoders(t *testing.T, v jsonx.Value, want string) {
	t.Helper()
	if got := encode(t, v); got != want {
		t.Fatalf("shared %s want %s", got, want)
	}
	body, err := jsonx.NewReplayableBody(v, nil)
	if err != nil {
		t.Fatal(err)
	}
	r, err := body.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil || string(data) != want || body.ContentLength() != int64(len(data)) {
		t.Fatalf("runtime %s want %s, %v", data, want, err)
	}
}

func TestRawJSONValues(t *testing.T) {
	for _, token := range []string{"true", "false", "null", `"\u0061"`, "1", "-0", "1e400"} {
		raw, err := jsonx.RawJSON(token)
		if err != nil || !jsonx.IsRawJSON(raw) || jsonx.IsObject(raw) || jsonx.IsRawNumber(raw) != (token[0] == '1' || token[0] == '-') {
			t.Fatal(token, raw, err)
		}
		if text, ok := jsonx.RawJSONText(raw); !ok || text != token {
			t.Fatal(text)
		}
		checkEncoders(t, jsonx.NewArray(jsonx.Clone(raw)), "["+token+"]")
	}
	for _, token := range []string{"[]", "{}", " true", "true "} {
		if _, err := jsonx.RawJSON(token); !errors.As(err, new(*jsonx.SyntaxError)) {
			t.Fatal(token, err)
		}
	}
	plain := jsonx.NewObject(jsonx.M("rawJSON", "true"))
	if jsonx.IsRawJSON(plain) || jsonx.IsRawNumber(plain) || jsonx.IsLazyText(jsonx.LazyText{}) {
		t.Fatal("invalid identity")
	}
	checkEncoders(t, plain, `{"rawJSON":"true"}`)
}

func TestReplaceJSONValue(t *testing.T) {
	var keys []string
	obj := jsonx.NewObject()
	obj.Set("toJSON", jsonx.ToJSONFunc(func(receiver jsonx.Value, key string) (jsonx.Value, error) {
		if receiver != obj {
			t.Fatal("receiver")
		}
		keys = append(keys, key)
		return obj, nil
	}))
	obj.Set("x", true)
	checkEncoders(t, obj, `{"x":true}`)
	b := false
	fn := func() {}
	checkEncoders(t, jsonx.NewArray(obj, jsonx.NewObject(jsonx.M("k", obj), jsonx.M("fn", fn)), fn, jsonx.Symbol("s"), &b), `[{"x":true},{"k":{"x":true}},null,null,false]`)
	if !slices.Equal(keys, []string{"", "", "0", "k", "0", "k"}) {
		t.Fatal(keys)
	}
	checkEncoders(t, fn, "null")
	cause := errors.New("callback")
	obj.Set("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) { return nil, cause }))
	if _, err := jsonx.Encode(obj); err != cause {
		t.Fatal(err)
	}
	if _, err := jsonx.NewReplayableBody(obj, nil); err != cause {
		t.Fatal(err)
	}
	if _, err := jsonx.Encode(big.NewInt(1)); !errors.As(err, new(*jsonx.TypeError)) || err.Error() != "Do not know how to serialize a BigInt" {
		t.Fatal(err)
	}
}

func TestToJSONMutatesParent(t *testing.T) {
	for _, stream := range []bool{false, true} {
		parent := jsonx.NewObject()
		child := jsonx.NewObject(jsonx.M("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) {
			parent.Delete("b")
			parent.Set("c", true)
			parent.Set("d", true)
			return nil, nil
		})))
		parent.Set("a", child)
		parent.Set("b", false)
		parent.Set("c", false)
		const want = `{"a":null,"c":true}`
		if stream {
			var got []byte
			for part, err := range jsonx.EncodeChunks(parent) {
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, part...)
			}
			if string(got) != want {
				t.Fatal(string(got))
			}
		} else if got := encode(t, parent); got != want {
			t.Fatal(got)
		}
	}
}
