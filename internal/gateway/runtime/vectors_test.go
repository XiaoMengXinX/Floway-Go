package gwruntime_test

import (
	"bytes"
	"compress/zlib"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func TestVectors(t *testing.T) {
	platform.InitRuntimeKind(platform.RuntimeNode)
	db, stores := authFixture(t)
	// Auth and runtime info share platform environment, and encoding cases change
	// the registered encoders. Other vector groups can run their cases in parallel.
	parallel := func(run func(*testvec.Case)) func(*testvec.Case) {
		return func(c *testvec.Case) { c.TB.(*testing.T).Parallel(); run(c) }
	}
	testvec.Run(t, testvec.Handlers{
		"auth":                  func(c *testvec.Case) { authCase(c, db, stores) },
		"contextAccessors":      parallel(accessorCase),
		"encodedJsonResponse":   encodingCase,
		"internalErrorResponse": parallel(internalErrorCase),
		"negotiateContentEncoding": parallel(func(c *testvec.Case) {
			accept, _ := c.Arg(0).(string)
			coding := gwruntime.NegotiateContentEncoding(accept, stringsOf(testvec.Arg[*jsonx.Array](c, 1)))
			if coding == "" {
				c.Check(nil, nil)
			} else {
				c.Check(coding, nil)
			}
		}),
		"runtimeInfo": func(c *testvec.Case) {
			setEnv(c)
			if c.Field("symbol") == "getRuntimeLocation" {
				c.Check(gwruntime.GetRuntimeLocation(), nil)
				return
			}
			info := gwruntime.GetRuntimeInfo()
			c.Check(object("kind", info.Kind, "runtimeLocation", info.RuntimeLocation), nil)
		},
		"shortId": parallel(func(c *testvec.Case) {
			id := testvec.Field[*jsonx.Array](c, "uuids").At(0).(string)
			c.Check(gwruntime.ShortIDFromUUID(testvec.Arg[string](c, 0), id), nil)
		}),
		"uninitialized": parallel(func(c *testvec.Case) {
			var rs gwruntime.Resolvers
			switch c.Field("symbol") {
			case "backgroundSchedulerFromContext":
				c.Check(rs.BackgroundSchedulerFromContext(nil))
			case "gatewayRuntimeBindingsFromContext":
				c.Check(rs.GatewayRuntimeBindingsFromContext(nil))
			case "webSocketUpgradeResolver":
				c.Check(rs.WebSocketUpgradeResolver(), nil)
			default:
				c.Fatal(c.Field("symbol"))
			}
		}),
		"zValidator": parallel(validationCase),
	})
}

func setEnv(c *testvec.Case) {
	env := testvec.Field[*jsonx.Object](c, "env")
	platform.InitEnv(env.String)
}

func object(fields ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(fields); i += 2 {
		o.Set(fields[i].(string), testvec.Normalize(fields[i+1]))
	}
	return o
}

func stringsOf(a *jsonx.Array) []string {
	if a == nil {
		return nil
	}
	values := make([]string, a.Len())
	for i, v := range a.All() {
		values[i] = v.(string)
	}
	return values
}

func headers(input *jsonx.Array) http.Header {
	h := make(http.Header)
	for _, v := range input.All() {
		pair := v.(*jsonx.Array)
		h.Add(pair.At(0).(string), strings.Trim(pair.At(1).(string), " \t\r\n"))
	}
	return h
}

func headerPairs(h http.Header) *jsonx.Array {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, strings.ToLower(name))
	}
	slices.Sort(names)
	pairs := jsonx.NewArray()
	for _, name := range names {
		pairs.Append(jsonx.NewArray(name, strings.Join(h.Values(name), ", ")))
	}
	return pairs
}

func request(input *jsonx.Object) *http.Request {
	method, _ := input.String("method")
	target, _ := input.String("url")
	if target == "" {
		target = "/"
		method = "POST"
	}
	body, _ := input.String("body")
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	raw, _ := input.Array("headers")
	r.Header = headers(raw)
	return r
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func encodingCase(c *testvec.Case) {
	if c.Field("encoders") == "node" {
		platform.InitContentEncoders([]platform.ContentEncoder{
			{Coding: "br", Encode: func(data []byte) []byte {
				var out bytes.Buffer
				w := brotli.NewWriterLevel(&out, 4)
				must(w.Write(data))
				if err := w.Close(); err != nil {
					c.Fatal(err)
				}
				return out.Bytes()
			}},
			{Coding: "zstd", Encode: func(data []byte) []byte {
				w := must(zstd.NewWriter(nil))
				defer w.Close()
				return w.EncodeAll(data, nil)
			}},
		})
	} else {
		platform.InitContentEncoders(nil)
	}
	raw, _ := c.Arg(2).(*jsonx.Object)
	lines, _ := raw.Array("headers")
	status, _ := jsonx.ReadSafeInteger(raw.Field("status"))
	text, _ := raw.String("statusText")
	init := gwruntime.ResponseInit{Status: int(status), StatusSet: raw.Has("status"), StatusText: text, Header: headers(lines)}
	resp, err := gwruntime.EncodedJSONResponse(headers(testvec.Arg[*jsonx.Array](c, 0)), c.Arg(1), init)
	if err != nil {
		c.Check(nil, err)
		return
	}
	w := httptest.NewRecorder()
	if err := resp.Write(w, httptest.NewRequest("GET", "/", nil)); err != nil {
		c.Fatal(err)
	}
	h, body := w.Header(), w.Body.Bytes()
	if h.Get("Content-Length") != strconv.Itoa(len(body)) {
		c.Fatalf("length %s, sent %d", h.Get("Content-Length"), len(body))
	}
	if coding := h.Get("Content-Encoding"); coding != "" {
		h.Set("Content-Length", "<encoded length>")
		switch coding {
		case "br":
			body = must(io.ReadAll(brotli.NewReader(bytes.NewReader(body))))
		case "zstd":
			reader := must(zstd.NewReader(nil))
			defer reader.Close()
			body = must(reader.DecodeAll(body, nil))
		case "gzip":
			body = must(platform.GunzipBytes(body))
		case "deflate":
			reader := must(zlib.NewReader(bytes.NewReader(body)))
			defer reader.Close()
			body = must(io.ReadAll(reader))
		default:
			c.Fatal(coding)
		}
	}
	c.Check(object("status", w.Code, "statusText", resp.StatusText, "headers", headerPairs(h), "body", body), nil)
}

type describedError struct {
	name, message string
	cause         any
}

func (e describedError) Error() string           { return e.message }
func (e describedError) ErrorName() string       { return e.name }
func (e describedError) CauseValue() jsonx.Value { return e.cause }

func vectorError(input *jsonx.Object) error {
	name, _ := input.String("name")
	if name == "" {
		name, _ = input.String("type")
	}
	if name == "" {
		name = "Error"
	}
	message, _ := input.String("message")
	cause := input.Field("cause")
	if o, ok := cause.(*jsonx.Object); ok {
		switch {
		case o.Has("message"):
			cause = vectorError(o)
		case o.Has("$cyclic"):
			circular := jsonx.NewObject()
			circular.Set("self", circular)
			cause = circular
		case o.Has("$bigintCause"):
			cause = big.NewInt(5)
		}
	}
	return describedError{name, message, cause}
}

func internalErrorCase(c *testvec.Case) {
	w := httptest.NewRecorder()
	args, _ := c.Raw.Array("args")
	err := gwruntime.InternalErrorResponse(w, request(testvec.Arg[*jsonx.Object](c, 1)), vectorError(args.At(0).(*jsonx.Object)))
	if err != nil {
		c.Fatal(err)
	}
	payload := must(jsonx.Parse(w.Body.String())).(*jsonx.Object)
	for detail, _ := payload.Object("error"); detail != nil; detail, _ = detail.Object("cause") {
		if stack, ok := detail.String("stack"); ok && stack != "" {
			detail.Set("stack", "<stack>")
		}
	}
	c.Check(object("status", w.Code, "headers", headerPairs(w.Header()), "json", payload), nil)
}

func validationCase(c *testvec.Case) {
	schema := zodx.Object(
		zodx.F("name", zodx.String().Min(1)),
		zodx.F("version", zodx.Literal(2).Message("version must be 2").ExactOptional()),
	)
	if c.Arg(1) == "query" {
		schema = zodx.Object(
			zodx.F("limit", zodx.Preprocess(func(v jsonx.Value) jsonx.Value { return jsonx.Float(zodx.ToNumber(v)) }, zodx.Number().Int().Max(10)).ExactOptional()),
			zodx.F("tag", zodx.Union(zodx.String(), zodx.Array(zodx.String())).ExactOptional()),
		)
	}
	valid, err := gwruntime.Validate(request(testvec.Arg[*jsonx.Object](c, 2)), testvec.Arg[string](c, 0), schema)
	if invalid, ok := err.(*zodx.RequestError); ok {
		c.Check(object("status", invalid.Status, "json", object("error", invalid.Message)), nil)
	} else {
		c.Check(object("status", 200, "json", object("valid", valid)), err)
	}
}
