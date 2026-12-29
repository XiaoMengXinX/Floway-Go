package proxy

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"math/big"
	"slices"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/proxytest"
	"github.com/XiaoMengXinX/Floway-Go/internal/proxy/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	bytesArg := testvec.Arg[[]byte]
	stringArg := testvec.Arg[string]
	target := func(c *testvec.Case) Target { return Target{stringArg(c, 0), testvec.IntArg(c, 1)} }
	configArg := func(c *testvec.Case) shared.Config { return proxytest.Config(testvec.Arg[*jsonx.Object](c, 0)) }

	testvec.RunWith(t, testvec.Options{Markers: markers, Parallel: true}, testvec.Handlers{
		"copy": func(c *testvec.Case) { c.Check(bytes.Clone(bytesArg(c, 0)), nil) },
		"concat": func(c *testvec.Case) {
			c.Check(append([]byte{}, slices.Concat(bytesArg(c, 0), bytesArg(c, 1))...), nil)
		},
		"formatHostForUri":  func(c *testvec.Case) { c.Check(formatHostForURI(stringArg(c, 0)), nil) },
		"base64EncodeBytes": func(c *testvec.Case) { c.Check(base64.StdEncoding.EncodeToString(bytesArg(c, 0)), nil) },
		"hexDecode":         func(c *testvec.Case) { c.Check(jsonx.DecodeHex(stringArg(c, 0))) },
		"findDoubleCrlfFrom": func(c *testvec.Case) {
			c.Check(findDoubleCRLF(bytesArg(c, 0), testvec.IntArg(c, 1)), nil)
		},
		"randomBytes": func(c *testvec.Case) {
			c.Check(newDialer(Options{sources: (&scenario{c: c}).sources()}).randomBytes(testvec.IntArg(c, 0)))
		},
		"encodeAtypAddress": func(c *testvec.Case) {
			object := testvec.Arg[*jsonx.Object](c, 1)
			number := func(key string) byte {
				value, _ := jsonx.ReadSafeInteger(object.Field(key))
				return byte(value)
			}
			c.Check(appendAddress(nil, stringArg(c, 0), addressTypes{number("v4"), number("domain"), number("v6")}), nil)
		},
		"ProxyDialError": func(c *testvec.Case) {
			err := newDialError(Stage(stringArg(c, 1)), stringArg(c, 0), &httpx.SystemError{Name: "Error", Message: "why"})
			want := c.Raw.Field("result").(*jsonx.Object)
			description := jsonx.NewObject()
			for _, key := range []string{"name", "message", "stage", "cause"} {
				description.Set(key, want.Field(key))
			}
			c.Diff("error", jsonx.NewObject(jsonx.M("$error", description)), err)
			c.Diff("transportFailure", want.Field("transportFailure"), err.TransportFailure())
			c.Diff("failoverEligible", want.Field("failoverEligible"), httpx.IsFailoverTransportError(err))
		},
		"assertValidTargetPort": func(c *testvec.Case) {
			port := testvec.Arg[jsonx.Number](c, 0)
			c.Check(jsonx.Undefined, validateTargetPort(port.Float64(), stringArg(c, 1)))
		},
		"assertValidTargetHost": func(c *testvec.Case) {
			limit := 0
			if options, ok := c.Arg(2).(*jsonx.Object); ok {
				maxBytes, _ := jsonx.ReadSafeInteger(options.Field("maxBytes"))
				limit = int(maxBytes)
			}
			c.Check(jsonx.Undefined, validateTargetHost(stringArg(c, 0), stringArg(c, 1), limit))
		},
		"makeExactReader": func(c *testvec.Case) {
			source := newFakeSocket(context.Background(), &recorder{})
			for _, chunk := range testvec.Arg[*jsonx.Array](c, 0).All() {
				source.push(chunk.([]byte), nil)
			}
			source.push(nil, io.EOF)
			reader := newExactReader(source, stringArg(c, 1))
			results, _ := c.Raw.Array("result")
			for i, length := range testvec.Arg[*jsonx.Array](c, 2).All() {
				n, _ := jsonx.ReadSafeInteger(length)
				data, err := reader.read(int(n))
				want := results.At(i).(*jsonx.Object)
				if raw, failed := want.Get("error"); failed {
					c.Diff("error", jsonx.NewObject(jsonx.M("$error", raw)), err)
				} else {
					c.Diff("value", want.Field("value"), data)
				}
			}
		},
		"leNonce": func(c *testvec.Case) {
			// The counter is reached from its predecessor.
			modulus := new(big.Int).Lsh(big.NewInt(1), 8*aeadNonceBytes)
			before := new(big.Int).Sub(testvec.Arg[*big.Int](c, 0), big.NewInt(1))
			var counter nonce
			before.Mod(before, modulus).FillBytes(counter[:])
			slices.Reverse(counter[:])
			counter.advance()
			c.Check(counter[:], nil)
		},
		"makeAead": func(c *testvec.Case) {
			kind := aesGCM
			if stringArg(c, 0) == "chacha" {
				kind = chaCha20Poly1305
			}
			cipher, at, data := newAEAD(kind, bytesArg(c, 1)), nonce(bytesArg(c, 2)), bytesArg(c, 3)
			if op, _ := c.Raw.String("op"); op == "encrypt" {
				c.Check(cipher.Seal(nil, at[:], data, nil), nil)
				return
			}
			c.Check(cipher.decrypt(at, data))
		},
		"evpBytesToKey": func(c *testvec.Case) {
			password, ok := c.Arg(0).([]byte)
			if !ok {
				password = shared.UTF8Bytes(stringArg(c, 0))
			}
			c.Check(evpBytesToKey(password, testvec.IntArg(c, 1)), nil)
		},
		"buildSsAddress":            func(c *testvec.Case) { c.Check(buildShadowsocksAddress(target(c))) },
		"buildSocks5ConnectRequest": func(c *testvec.Case) { c.Check(buildSOCKS5ConnectRequest(target(c))) },
		"buildSs2022RequestHeader": func(c *testvec.Case) {
			c.Check(newDialer(Options{sources: (&scenario{c: c}).sources()}).buildShadowsocks2022Header(target(c)))
		},
		"buildTrojanRequestHeader": func(c *testvec.Case) {
			c.Check(buildTrojanHeader(stringArg(c, 0), targetArg(c, 1).Target))
		},
		"buildRealityAad": func(c *testvec.Case) { c.Check(buildREALITYAdditionalData(bytesArg(c, 0)), nil) },
		"buildRealitySessionId": func(c *testvec.Case) {
			var version [3]int
			for i, part := range testvec.Arg[*jsonx.Array](c, 0).All() {
				value, _ := jsonx.ReadSafeInteger(part)
				version[i] = int(value)
			}
			c.Check(buildREALITYSessionID(version, int64(testvec.IntArg(c, 1)), bytesArg(c, 2)))
		},
		"parseShortId": func(c *testvec.Case) {
			var text *string
			if value, ok := c.Arg(0).(string); ok {
				text = &value
			}
			c.Check(parseShortID(text))
		},
		"extractEd25519RawPubKey": func(c *testvec.Case) { c.Check(extractEd25519PublicKey(bytesArg(c, 0))) },
		"verifyRealityLeaf": func(c *testvec.Case) {
			c.Check(jsonx.Undefined, verifyREALITYLeaf(bytesArg(c, 0), bytesArg(c, 1), bytesArg(c, 2)))
		},

		"dialHttpConnect":     dialScenario((*dialer).dialHTTPConnect),
		"dialSocks5":          dialScenario((*dialer).dialSOCKS5),
		"dialShadowsocks":     dialScenario((*dialer).dialShadowsocks),
		"dialShadowsocks2022": dialScenario((*dialer).dialShadowsocks2022),
		"dialTrojan":          dialScenario((*dialer).dialTrojan),
		"dialVlessTcpTls":     dialScenario((*dialer).dialVLESSTCP),
		"dialVlessWsTls":      dialScenario((*dialer).dialVLESSWebSocket),
		"dialReality":         dialScenario((*dialer).dialREALITY),
		"dial":                streamScenario(dial),
		"runProxiedRequest": requestScenario(1, func(ctx context.Context, c *testvec.Case, target RequestTarget, request *httpx.Request, options Options) (*httpx.Response, error) {
			return RunRequest(ctx, configArg(c), target, request, options)
		}),
		"runDirectConnectRequest": requestScenario(0, func(ctx context.Context, _ *testvec.Case, target RequestTarget, request *httpx.Request, options Options) (*httpx.Response, error) {
			return RunDirectRequest(ctx, target, request, options)
		}),
		"runProxiedWebSocket": webSocketScenario(1, func(ctx context.Context, c *testvec.Case, target RequestTarget, request *WebSocketRequest, options Options) (httpx.WebSocketConn, error) {
			return ConnectWebSocket(ctx, configArg(c), target, request, options)
		}),
		"runDirectConnectWebSocket": webSocketScenario(0, func(ctx context.Context, _ *testvec.Case, target RequestTarget, request *WebSocketRequest, options Options) (httpx.WebSocketConn, error) {
			return ConnectWebSocketDirect(ctx, target, request, options)
		}),
	})
}
