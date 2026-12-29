package jsonx_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"iter"
	"math/big"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// chunkMarkers reads {"chunkLengths", "$bytes" or "$sha256" and "byteLength"},
// which describes a [][]byte.
var chunkMarkers = testvec.Markers{
	"chunkLengths": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		d.Consume("$bytes", "$sha256", "byteLength")
		content := marker.ShallowCopy()
		content.Delete("chunkLengths")
		decoded, err := d.Decode(content)
		return wantChunks{lengths: marker.Field("chunkLengths"), content: decoded}, err
	},
}

type wantChunks struct{ lengths, content any }

func (want wantChunks) Match(got any) string {
	lengths := []int{}
	var content []byte
	for _, chunk := range got.(*jsonx.Array).All() {
		lengths = append(lengths, len(chunk.([]byte)))
		content = append(content, chunk.([]byte)...)
	}
	if diff := testvec.Diff(want.lengths, lengths); diff != "" {
		return "chunk lengths: " + diff
	}
	return testvec.Diff(want.content, append([]byte{}, content...))
}

func TestVectors(t *testing.T) {
	t.Parallel()
	optional := func(value any, ok bool) any {
		if !ok {
			return jsonx.Undefined
		}
		return value
	}
	nullable := func(value any, ok bool) any {
		if !ok {
			return nil
		}
		return value
	}
	predicate := func(test func(jsonx.Value) bool) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(test(c.Arg(0)), nil) }
	}
	decode := func(decode func(string) ([]byte, error)) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(decode(testvec.Arg[string](c, 0))) }
	}
	canonical := func(decode func(string) ([]byte, bool)) func(*testvec.Case) {
		return func(c *testvec.Case) {
			data, ok := decode(testvec.Arg[string](c, 0))
			c.Check(nullable(data, ok), nil)
		}
	}
	encode := func(encode func([]byte) string) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(encode(testvec.Arg[[]byte](c, 0)), nil) }
	}
	length := func(length func(jsonx.Value) (int64, bool)) func(*testvec.Case) {
		return func(c *testvec.Case) {
			n, ok := length(c.Arg(0))
			c.Check(nullable(n, ok), nil)
		}
	}
	requireInteger := func(require func(jsonx.Value, string) (int64, error)) func(*testvec.Case) {
		return func(c *testvec.Case) { c.Check(require(c.Arg(0), testvec.Arg[string](c, 1))) }
	}

	testvec.RunWith(t, testvec.Options{Markers: chunkMarkers, Parallel: true}, testvec.Handlers{
		"decodeForgivingBase64":    decode(jsonx.DecodeForgivingBase64),
		"decodeForgivingBase64url": decode(jsonx.DecodeForgivingBase64URL),
		"decodeHex":                decode(jsonx.DecodeHex),
		"decodeCanonicalBase64":    canonical(jsonx.DecodeCanonicalBase64),
		"decodeCanonicalBase64url": canonical(jsonx.DecodeCanonicalBase64URL),
		"encodeBase64":             encode(base64.StdEncoding.EncodeToString),
		"encodeBase64url":          encode(base64.RawURLEncoding.EncodeToString),
		"encodeHex":                encode(hex.EncodeToString),

		"rawJsonNumber": func(c *testvec.Case) { c.Check(jsonx.RawNumber(testvec.Arg[string](c, 0))) },
		"isRawNumber":   predicate(jsonx.IsRawNumber),
		"isJsonNumber":  predicate(jsonx.IsNumber),
		"jsonNumberText": func(c *testvec.Case) {
			c.Check(testvec.Arg[jsonx.Number](c, 0).String(), nil)
		},
		"readFiniteJsonNumber": func(c *testvec.Case) {
			value, ok := jsonx.ReadFinite(c.Arg(0))
			c.Check(optional(value, ok), nil)
		},
		"readSafeJsonInteger": func(c *testvec.Case) {
			value, ok := jsonx.ReadSafeInteger(c.Arg(0))
			c.Check(optional(value, ok), nil)
		},
		"requireFiniteJsonNumber": func(c *testvec.Case) {
			c.Check(jsonx.RequireFinite(c.Arg(0), testvec.Arg[string](c, 1)))
		},
		"requireSafeJsonInteger":            requireInteger(jsonx.RequireSafeInteger),
		"requireNonNegativeSafeJsonInteger": requireInteger(jsonx.RequireNonNegativeSafeInteger),
		"parseJsonNumber": func(c *testvec.Case) {
			c.Check(jsonx.ParseNumber(c.Arg(0), testvec.Arg[string](c, 1)))
		},
		"jsonInteger": func(c *testvec.Case) { c.Check(jsonx.BigInt(testvec.Arg[*big.Int](c, 0)), nil) },

		"parseJSONWithRawNumbers": func(c *testvec.Case) {
			value, err := jsonx.Parse(testvec.Arg[string](c, 0))
			if name, _ := c.Raw.String("name"); strings.HasPrefix(name, "deep ") {
				encoded, _ := jsonx.Encode(value)
				value = jsonx.Int(int64(len(encoded)))
			}
			c.Check(value, err)
		},
		"parsePartialJSONWithRawNumbers": func(c *testvec.Case) {
			c.Check(jsonx.ParsePartial(testvec.Arg[string](c, 0)))
		},
		"isJsonObject":   predicate(jsonx.IsObject),
		"cloneJsonValue": func(c *testvec.Case) { c.Check(jsonx.Clone(c.Arg(0)), nil) },

		"sliceEndOutsideSurrogatePair": func(c *testvec.Case) {
			text, offset, limit := testvec.Arg[string](c, 0), testvec.IntArg(c, 1), testvec.IntArg(c, 2)
			c.Check(jsonx.SliceEndOutsideSurrogatePair(text, offset, limit), nil)
		},
		"jsonEscapedStringUtf8ByteLength": func(c *testvec.Case) {
			c.Check(jsonx.EscapedLen(testvec.Arg[string](c, 0)), nil)
		},
		"emitJsonStringContentBytes": func(c *testvec.Case) {
			c.Check(collect(jsonx.EscapedChunks(testvec.Arg[string](c, 0))), nil)
		},
		"encodeJsonBody": func(c *testvec.Case) { c.Check(jsonx.Encode(c.Arg(0))) },
		"jsonByteChunks": func(c *testvec.Case) {
			c.Check(encodeChunks(c.Arg(0)))
		},

		"isLazyText":          predicate(jsonx.IsLazyText),
		"isTextValue":         predicate(jsonx.IsText),
		"isTextValueNonEmpty": predicate(jsonx.IsTextNonEmpty),
		"containsLazyText":    predicate(jsonx.ContainsLazyText),
		"createLazyText": func(c *testvec.Case) {
			chunks, err := testvec.LazyChunks(testvec.Arg[*jsonx.Array](c, 0))
			c.Check(jsonx.NewText(chunks...), err)
		},
		"concatTextValues": func(c *testvec.Case) { c.Check(jsonx.ConcatText(c.Args()...), nil) },
		"lazy": func(c *testvec.Case) {
			args := c.Args()
			var parts []jsonx.Value
			for i, literal := range args[0].(*jsonx.Array).All() {
				if i > 0 {
					parts = append(parts, args[i])
				}
				parts = append(parts, literal)
			}
			c.Check(jsonx.ConcatText(parts...), nil)
		},
		"canonicalBase64DecodedByteLength":        length(jsonx.CanonicalBase64DecodedLen),
		"strictBinaryLazyBase64DecodedByteLength": length(jsonx.StrictLazyBase64DecodedLen),
		"matchInlineDataUrlPrefix": func(c *testvec.Case) {
			match, ok, err := jsonx.MatchInlineDataURLPrefix(c.Arg(0))
			c.Check(nullable(jsonx.NewObject(
				jsonx.M("header", match.Header), jsonx.M("mimeType", match.MimeType), jsonx.M("rest", match.Rest),
			), ok), err)
		},

		"unspillLazyText": func(c *testvec.Case) {
			store := newMemoryStore(c)
			got, err := jsonx.UnspillText(c.Context(), c.Arg(0), store.orNil(), nil)
			c.Check(got, err)
			store.checkGets(c)
		},
		"unspillAllLazyText": func(c *testvec.Case) {
			store, input := newMemoryStore(c), c.Arg(0)
			before, _ := jsonx.Encode(input)
			got, err := jsonx.UnspillAll(c.Context(), input, store.orNil(), nil)
			checkUnspilled(c, input, before, got, err)
			store.checkGets(c)
		},
		"unspillLazyFields": func(c *testvec.Case) {
			store, input := newMemoryStore(c), c.Arg(0)
			before, _ := jsonx.Encode(input)
			rules := testvec.Arg[*jsonx.Object](c, 1).Field("rules").(*jsonx.Array)
			calls := []string{}
			got, err := jsonx.UnspillFields(c.Context(), input, store.orNil(), func(parent *jsonx.Object, key string) bool {
				calls = append(calls, key)
				return slices.ContainsFunc(rules.Items(), func(rule jsonx.Value) bool {
					wantType, wantKey := rule.(*jsonx.Array).At(0), rule.(*jsonx.Array).At(1)
					return wantKey == key && (wantType == nil || wantType == parent.Field("type"))
				})
			})
			checkUnspilled(c, input, before, got, err)
			c.Diff("matchCalls", c.Raw.Field("matchCalls"), calls)
			store.checkGets(c)
		},
		"jsonReplayableBody": replayableBodyScenario,
	})
}

func encodeChunks(v jsonx.Value) (all [][]byte, err error) {
	for chunk, err := range jsonx.EncodeChunks(v) {
		if err != nil {
			return all, err
		}
		all = append(all, bytes.Clone(chunk))
	}
	return all, nil
}

func collect(chunks iter.Seq[[]byte]) (all [][]byte) {
	for chunk := range chunks {
		all = append(all, bytes.Clone(chunk))
	}
	return all
}

func checkUnspilled(c *testvec.Case, input jsonx.Value, before []byte, got jsonx.Value, err error) {
	c.Check(got, err)
	if err == nil {
		c.Diff("sameIdentity", c.Raw.Field("sameIdentity"), got == input)
	}
	if after, _ := jsonx.Encode(input); !bytes.Equal(before, after) {
		c.Error("input was modified")
	}
}

// memoryStore serves the "blobs" of an unspill vector.
type memoryStore struct {
	jsonx.BlobStore
	blobs *jsonx.Object // nil if the vector passes no store
	mu    sync.Mutex
	gets  []string
}

func newMemoryStore(c *testvec.Case) *memoryStore {
	blobs, _ := c.Field("blobs").(*jsonx.Object)
	return &memoryStore{blobs: blobs}
}

func (s *memoryStore) orNil() jsonx.BlobStore {
	if s.blobs == nil {
		return nil
	}
	return s
}

func (s *memoryStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets = append(s.gets, key)
	data, _ := s.blobs.Field(key).([]byte)
	return data, nil
}

// checkGets ignores order: reads start in document order but run concurrently.
func (s *memoryStore) checkGets(c *testvec.Case) {
	var want []string
	for _, key := range testvec.Field[*jsonx.Array](c, "gets").All() {
		want = append(want, key.(string))
	}
	slices.Sort(want)
	slices.Sort(s.gets)
	if !slices.Equal(want, s.gets) {
		c.Errorf("read blobs %q, want %q", s.gets, want)
	}
}

func TestUnspillCacheByKeyAndEncoding(t *testing.T) {
	store := &memoryStore{blobs: jsonx.NewObject(jsonx.M("k", []byte("ab")))}
	cache := new(jsonx.BlobCache)
	ref := jsonx.BlobRef{FileKey: "k", Encoding: jsonx.BlobUTF8}
	for _, tc := range []struct {
		encoding jsonx.BlobEncoding
		want     string
	}{
		{jsonx.BlobUTF8, "ab"},
		{jsonx.BlobBase64Binary, "YWI="},
		{jsonx.BlobUTF8, "ab"},
	} {
		ref.Encoding = tc.encoding
		ref.RawByteLength++
		got, err := jsonx.UnspillText(t.Context(), jsonx.NewText(jsonx.BlobChunk(ref)), store, cache)
		if err != nil || got != tc.want {
			t.Fatalf("%s: got %q, %v", tc.encoding, got, err)
		}
	}
	if len(store.gets) != 2 {
		t.Fatalf("reads %v", store.gets)
	}
}
