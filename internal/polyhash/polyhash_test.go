package polyhash_test

import (
	"math/big"
	"math/rand/v2"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/polyhash"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func deriveKey(secret, domain any) (*polyhash.Key, error) {
	data, ok := secret.([]byte)
	if !ok {
		data = []byte(jsonx.ToWellFormed(secret.(string)))
	}
	return polyhash.DeriveKey(data, domain.(string))
}

var deriveCached = sync.OnceValue(func() func(*jsonx.Object) (any, error) {
	var mu sync.Mutex
	keys := map[string]*polyhash.Key{}
	return func(parameters *jsonx.Object) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		id, err := jsonx.Encode(parameters)
		if err != nil {
			return nil, err
		}
		if key, ok := keys[string(id)]; ok {
			return key, nil
		}
		key, err := deriveKey(parameters.Field("secret"), parameters.Field("domain"))
		keys[string(id)] = key
		return key, err
	}
})()

var markers = testvec.Markers{
	"$polyKey": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		parameters, err := d.Decode(marker.Field("$polyKey"))
		if err != nil {
			return nil, err
		}
		return deriveCached(parameters.(*jsonx.Object))
	},
}

// integer converts a length argument. A number that int64 cannot hold exactly
// becomes -1, which is as invalid as the original.
func integer(v any) int64 {
	if number, ok := v.(jsonx.Number); ok && number.Float64() == float64(int64(number.Float64())) {
		return int64(number.Float64())
	}
	return -1
}

func toDigest(v any) (polyhash.Digest, error) {
	object := v.(*jsonx.Object)
	hash, _ := object.Field("hash").(*big.Int)
	return polyhash.NewDigest(hash, integer(object.Field("byteLength")))
}

func fromDigest(d polyhash.Digest) any {
	return jsonx.NewObject(jsonx.M("hash", d.Hash()), jsonx.M("byteLength", jsonx.Int(d.ByteLength())))
}

func TestVectors(t *testing.T) {
	t.Parallel()
	key := func(c *testvec.Case) *polyhash.Key { return testvec.Arg[*polyhash.Key](c, 0) }
	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, testvec.Handlers{
		"EMPTY_POLY_HASH_DIGEST": func(c *testvec.Case) { c.Check(fromDigest(polyhash.Digest{}), nil) },
		"derivePolyHashKey": func(c *testvec.Case) {
			key, err := deriveKey(c.Arg(0), c.Arg(1))
			if err != nil {
				c.CheckError(err)
				return
			}
			probe := key.HashString("same input")
			c.Check(jsonx.NewObject(
				jsonx.M("r", key.HashBytes([]byte{1, 0}).Hash()),
				jsonx.M("probe", fromDigest(probe)),
				jsonx.M("finalizedEmpty", key.FinalizeHex(polyhash.Digest{})),
				jsonx.M("finalizedProbe", key.FinalizeHex(probe)),
			), nil)
		},
		"hashBytes": func(c *testvec.Case) {
			c.Check(fromDigest(key(c).HashBytes(testvec.Arg[[]byte](c, 1))), nil)
		},
		"hashUtf8String": func(c *testvec.Case) {
			c.Check(fromDigest(key(c).HashString(testvec.Arg[string](c, 1))), nil)
		},
		"combinePolyHash": func(c *testvec.Case) {
			left, err := toDigest(c.Arg(1))
			var right, combined polyhash.Digest
			if err == nil {
				right, err = toDigest(c.Arg(2))
			}
			if err == nil {
				combined, err = key(c).Combine(left, right)
			}
			c.Check(fromDigest(combined), err)
		},
		"finalizePolyHashHex": func(c *testvec.Case) {
			digest, err := toDigest(c.Arg(1))
			c.Check(key(c).FinalizeHex(digest), err)
		},
		"formatPolyHashDigestHex": func(c *testvec.Case) {
			digest, err := toDigest(c.Arg(0))
			c.Check(digest.HashHex(), err)
		},
		"parsePolyHashDigestHex": func(c *testvec.Case) {
			text, _ := c.Arg(0).(string)
			digest, err := polyhash.ParseDigestHex(text, integer(c.Arg(1)))
			c.Check(fromDigest(digest), err)
		},
		"createPolyHasher": hasherScenario,
	})
}

func hasherScenario(c *testvec.Case) {
	var initial polyhash.Digest
	if value := c.Arg(1); value != jsonx.Undefined {
		var err error
		if initial, err = toDigest(value); err != nil {
			c.CheckError(err)
			return
		}
	}
	hasher := testvec.Arg[*polyhash.Key](c, 0).NewHasher(initial)
	results, _ := c.Raw.Array("result")
	for i, op := range testvec.Field[*jsonx.Array](c, "ops").All() {
		op := op.(*jsonx.Array)
		var result any
		var err error
		switch op.At(0) {
		case "updateBytes":
			err = hasher.UpdateBytes(op.At(1).([]byte))
		case "updateUtf8String":
			err = hasher.UpdateString(op.At(1).(string))
		case "updateDigest":
			var digest polyhash.Digest
			if digest, err = toDigest(op.At(1)); err == nil {
				err = hasher.UpdateDigest(digest)
			}
		case "digest":
			result = fromDigest(hasher.Digest())
		default:
			c.Fatalf("unknown operation %v", op.At(0))
		}
		want := results.At(i)
		if object, ok := want.(*jsonx.Object); ok && object.Has("error") {
			c.Diff("operation", jsonx.NewObject(jsonx.M("$error", object.Field("error"))), err)
			continue
		}
		if err != nil {
			c.Errorf("operation %d: %v", i, err)
		}
		c.Diff("operation", want, result)
	}
}

// TestAgainstDefinition checks random input, split at random, against the
// defining formula evaluated with math/big.
func TestAgainstDefinition(t *testing.T) {
	t.Parallel()
	key, err := polyhash.DeriveKey([]byte("secret"), "")
	if err != nil {
		t.Fatal(err)
	}
	p := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 130), big.NewInt(5))
	r := key.HashBytes([]byte{1, 0}).Hash()
	random := rand.New(rand.NewPCG(5, 6))
	for range 60 {
		data := make([]byte, random.IntN(5000))
		want := new(big.Int)
		for i := range data {
			data[i] = byte(255 - random.IntN(2)*random.IntN(256))
			want.Mul(want, r).Add(want, big.NewInt(int64(data[i]))).Mod(want, p)
		}
		hasher := key.NewHasher(polyhash.Digest{})
		combined := polyhash.Digest{}
		for rest := data; len(rest) > 0; {
			n := random.IntN(len(rest) + 1)
			hasher.UpdateBytes(rest[:n])
			if combined, err = key.Combine(combined, key.HashBytes(rest[:n])); err != nil {
				t.Fatal(err)
			}
			rest = rest[n:]
		}
		whole := key.HashBytes(data)
		if whole.Hash().Cmp(want) != 0 || hasher.Digest() != whole || combined != whole {
			t.Fatalf("%d bytes: digests disagree", len(data))
		}
	}
}

func BenchmarkHashBytes(b *testing.B) {
	key, err := polyhash.DeriveKey([]byte("secret"), "")
	if err != nil {
		b.Fatal(err)
	}
	data := make([]byte, 1<<20)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		key.HashBytes(data)
	}
}
