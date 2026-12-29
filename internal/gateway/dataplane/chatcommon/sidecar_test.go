package chatcommon

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"sync"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

var testSecret = strings.Repeat("11", 32)

func TestSidecarVectors(t *testing.T) {
	t.Parallel()
	tv.RunFile(t, "../../../translate/roundtrip/testdata/vectors/sidecarCodec.json", tv.Options{Markers: translatetest.Markers(nil), Parallel: true}, func(c *tv.Case) {
		f, err := NewSidecarCodecFactory(tv.Arg[string](c, 0))
		if err != nil {
			c.Fatal(err)
		}
		codec := f.CodecFor(TranslatedAssistantTurn)
		if text(c.Raw, "symbol") == "sidecarCodec.decode" {
			v, ok, err := codec.Decode(tv.Arg[string](c, 1))
			if !ok {
				v = j.Undefined
			}
			c.Check(v, err)
			return
		}
		encoded, err := codec.Encode(c.JSArg(1))
		if err != nil {
			c.Fatal(err)
		}
		buf, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			c.Fatal(err)
		}
		encodedHex := hex.EncodeToString(buf[32:])
		if strings.HasSuffix(text(object(c.Raw, "result"), "cborHex"), "…") && len(encodedHex) > 4000 {
			encodedHex = encodedHex[:4000] + "…"
		}
		v, ok, err := codec.Decode(encoded)
		if err != nil || !ok {
			c.Fatal(ok, err)
		}
		c.CheckJS(j.NewObject(j.M("encoded", encoded), j.M("cborHex", encodedHex), j.M("decoded", v)))
	})
}

func TestCodecOwnership(t *testing.T) {
	t.Parallel()
	auth := &common.GatewayAuth{APIKey: &repo.APIKey{ServerSecret: testSecret}}
	f, err := SidecarCodecFactoryFor(auth)
	if err != nil {
		t.Fatal(err)
	}
	a, err := AffinityCodecFor(auth)
	if err != nil {
		t.Fatal(err)
	}
	codec := f.CodecFor(OpenAIResponsesHostedToolCall)
	encoded, err := codec.Encode(j.NewObject(j.M("raw", j.NewArray("v"))))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := f.CodecFor(TranslatedAssistantTurn).Decode(encoded); ok || err != nil {
		t.Fatal(ok, err)
	}
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			other, err := SidecarCodecFactoryFor(auth)
			if err != nil || other != f {
				t.Error("factory cache", err)
			}
			ac, err := AffinityCodecFor(auth)
			if err != nil || ac != a {
				t.Error("affinity cache", err)
			}
			v, ok, err := codec.Decode(encoded)
			if !ok || err != nil {
				t.Error(ok, err)
				return
			}
			raw := array(v.(*j.Object), "raw")
			if raw.At(0) != "v" {
				t.Error("shared decode result")
			}
			raw.Set(0, "changed")
		})
	}
	wg.Wait()
	another, err := SidecarCodecFactoryFor(&common.GatewayAuth{APIKey: auth.APIKey})
	if err != nil || another == f {
		t.Error("auth identity", err)
	}
}

func TestAuthenticatedErrors(t *testing.T) {
	t.Parallel()
	f, err := NewSidecarCodecFactory(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	codec := f.CodecFor(TranslatedAssistantTurn)
	if _, err := codec.Encode(j.Undefined); err == nil || err.Error() != "Sidecar payload must not be undefined" {
		t.Fatal(err)
	}
	for _, tc := range []struct{ data, message string }{
		{"80", "Authenticated sidecar envelope is invalid"},
		{"a0", "Authenticated sidecar domain is invalid"},
		{"a166646f6d61696e00", "Authenticated sidecar payload is missing"},
		{"a266646f6d61696e00677061796c6f6164f7", "Authenticated sidecar payload must not be undefined"},
		{"a266646f6d61696e00677061796c6f6164da00010003f6", "Raw JSON sidecar tag requires a string"},
		{"a266646f6d61696e00677061796c6f6164d6f6", "Base64 sidecar tag requires bytes"},
		{"a266646f6d61696e00677061796c6f6164d5f6", "Base64URL sidecar tag requires bytes"},
	} {
		b, err := hex.DecodeString(tc.data)
		if err != nil {
			t.Fatal(err)
		}
		encoded := base64.StdEncoding.EncodeToString(append(f.sign(b), b...))
		for range 2 {
			_, ok, err := codec.Decode(encoded)
			if ok || err == nil || err.Error() != tc.message || tv.ErrorName(err) != "TypeError" {
				t.Errorf("%s: %v", tc.data, err)
			}
		}
	}
	tagged := &roundtrip.TaggedValue{Tag: 65536, Value: j.NewArray(strings.Repeat("A", 24))}
	s, err := codec.Encode(tagged)
	if err != nil {
		t.Fatal(err)
	}
	v, ok, err := codec.Decode(s)
	if err != nil || !ok || !j.Equal(v.(*roundtrip.TaggedValue).Value, tagged.Value) {
		t.Fatal(v, err)
	}
}
