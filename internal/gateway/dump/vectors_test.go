package dump

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func str(o *jsonx.Object, key string) string        { v, _ := o.String(key); return v }
func obj(o *jsonx.Object, key string) *jsonx.Object { v, _ := o.Object(key); return v }
func arr(o *jsonx.Object, key string) *jsonx.Array  { v, _ := o.Array(key); return v }
func flag(o *jsonx.Object, key string) bool         { v, _ := o.Bool(key); return v }
func num(v any) int64                               { n, _ := jsonx.ReadSafeInteger(v); return n }
func ptrString(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}
func ptrStatus(v any) *int {
	if v == nil {
		return nil
	}
	n := int(num(v))
	return &n
}
func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func checkStep(c *testvec.Case, step *jsonx.Object, got any, err error) {
	c.Helper()
	if e, ok := step.Object("error"); ok {
		if flag(e, "sqlite") {
			if err == nil || err.Error() != str(e, "message") {
				c.Errorf("got %v want %s", err, str(e, "message"))
			}
		} else {
			c.Diff("error", object("$error", e), err)
		}
		return
	}
	must(c, err)
	c.Diff("step", step.Field("result"), got)
}

func TestVectors(t *testing.T) {
	markers := testvec.Markers{
		"$fill": func(_ *testvec.Decoder, m *jsonx.Object) (any, error) {
			a := arr(m, "$fill")
			return bytes.Repeat([]byte{byte(num(a.At(0)))}, int(num(a.At(1)))), nil
		},
		"$secret": func(_ *testvec.Decoder, m *jsonx.Object) (any, error) {
			return pipeline.NewSecret(str(m, "$secret")), nil
		},
		"$jsonText": func(_ *testvec.Decoder, m *jsonx.Object) (any, error) { return str(m, "$jsonText"), nil },
		"$gunzip":   func(d *testvec.Decoder, m *jsonx.Object) (any, error) { return d.Decode(m.Field("$gunzip")) },
	}
	parallel := func(f func(*testvec.Case)) func(*testvec.Case) {
		return func(c *testvec.Case) { c.TB.(*testing.T).Parallel(); f(c) }
	}
	ids := accumulatorClocks(t)
	testvec.RunWith(t, testvec.Options{Markers: markers}, testvec.Handlers{
		"storageCodec": parallel(codecVector), "dumpCodec": parallel(codecVector),
		"wire": parallel(wireVector), "stream": parallel(streamVector), "ulid": parallel(ulidVector),
		"storedCapture": parallel(captureVector), "httpCapture": parallel(httpVector),
		"registry":      registryVector,
		"accumulator":   parallel(func(c *testvec.Case) { accumulatorVector(c, ids[str(c.Raw, "name")]) }),
		"FileDumpStore": parallel(storeVector),
	})
}

func codecVector(c *testvec.Case) {
	a := c.Arg(0)
	label := ""
	if len(c.Args()) > 1 {
		label = c.Arg(1).(string)
	}
	switch str(c.Raw, "symbol") {
	case "encode":
		c.Check(DumpCodec.Encode(a.(*jsonx.Object)))
	case "decode":
		c.Check(DumpCodec.Decode(a.(string)))
	case "encodePersistedDumpMetadata":
		c.Check(EncodePersistedDumpMetadata(a.(*jsonx.Object), label))
	case "decodePersistedDumpMetadata":
		c.Check(DecodePersistedDumpMetadata(a.(string), label))
	case "encodeDumpHeaders":
		c.Check(EncodeDumpHeaders(a, label))
	case "decodeDumpHeaders":
		c.Check(DecodeDumpHeaders(a.(string), label))
	case "encodeDumpBodyDescriptor":
		c.Check(EncodeDumpBodyDescriptor(a, label))
	case "decodeDumpBodyDescriptor":
		c.Check(DecodeDumpBodyDescriptor(a.(string), label))
	case "validateDumpStreamEvents":
		c.Check(ValidateDumpStreamEvents(a, label))
	default:
		c.Fatal("unknown codec")
	}
}

func chunks(a *jsonx.Array) [][]byte {
	var result [][]byte
	for _, v := range a.All() {
		result = append(result, v.([]byte))
	}
	return result
}

func wireVector(c *testvec.Case) {
	var stream io.ReadCloser
	switch str(c.Raw, "symbol") {
	case "contentTypeOf":
		c.Check(ContentTypeOf(headerPairs(c.Arg(0).(*jsonx.Array))), nil)
		return
	case "redactSensitiveHeaders":
		c.Check(headerValues(RedactSensitiveHeaders(headerPairs(c.Arg(0).(*jsonx.Array)))), nil)
		return
	case "renderBody":
		if len(c.Args()) == 1 {
			stream = RenderBody("utf8", ChunksToStream(chunks(c.Arg(0).(*jsonx.Array))))
		} else {
			stream = RenderBody(c.Arg(0).(string), BytesToStream(c.Arg(1).([]byte)))
		}
	case "chooseBodyEncoding", "renderOpenBody":
		data := chunks(c.Arg(0).(*jsonx.Array))
		open := func() (io.ReadCloser, error) { return ChunksToStream(data), nil }
		ct := c.Arg(1).(string)
		if str(c.Raw, "symbol") == "chooseBodyEncoding" {
			c.Check(ChooseBodyEncoding(open, ct))
			return
		}
		stream = RenderOpenBody(open, ct)
	default:
		c.Fatal("unknown wire case")
	}
	data, err := ReadStreamBytes(stream)
	digest := obj(obj(obj(c.Raw, "result"), "output"), "$digest")
	if digest == nil {
		c.Check(string(data), err)
		return
	}
	must(c, err)
	if fmt.Sprintf("%x", sha256.Sum256(data)) != str(digest, "sha256") || int64(len(data)) != num(digest.Field("byteLength")) ||
		int64(jsonx.UTF16Len(string(data))) != num(digest.Field("utf16Length")) || !bytes.HasPrefix(data, []byte(str(digest, "head"))) {
		c.Fatal("wire digest mismatch")
	}
}

func streamVector(c *testvec.Case) {
	var stream io.ReadCloser
	switch str(c.Raw, "symbol") {
	case "bytesToStream":
		stream = BytesToStream(make([]byte, testvec.IntArg(c, 0)))
	case "chunksToStream":
		var data [][]byte
		for _, n := range c.Arg(0).(*jsonx.Array).All() {
			data = append(data, make([]byte, num(n)))
		}
		stream = ChunksToStream(data)
	case "jsonToStream":
		data, err := ReadStreamBytes(JSONToStream(c.Arg(0)))
		c.Check(string(data), err)
		return
	case "readStreamBytes":
		c.Check(ReadStreamBytes(ChunksToStream(chunks(c.Arg(0).(*jsonx.Array)))))
		return
	default:
		c.Fatal("unknown stream case")
	}
	sizes := []int{}
	for chunk, err := range ReadChunks(stream) {
		must(c, err)
		sizes = append(sizes, len(chunk))
	}
	c.Check(sizes, nil)
}

func randomBytes(c testing.TB, step *jsonx.Object) func([]byte) {
	return func(dst []byte) {
		random := arr(step, "random")
		if random.Len() != len(dst) {
			c.Fatal("unexpected random length")
		}
		for i, v := range random.All() {
			b, err := hex.DecodeString(v.(string))
			must(c, err)
			dst[i] = b[0]
		}
	}
}

func ulidVector(c *testvec.Case) {
	g := ulidGenerator{lastTimestamp: -1, lastGenerated: -1}
	for _, v := range arr(c.Raw, "steps").All() {
		step := v.(*jsonx.Object)
		g.random = randomBytes(c, step)
		id, err := g.next(step.Field("now").(jsonx.Number).Float64())
		checkStep(c, step, id, err)
	}
}

type disabledBroker struct {
	DumpBroker
	failure string
	calls   *jsonx.Array
}

func (b *disabledBroker) CloseChannel(_ context.Context, id, reason string) error {
	b.calls.Append(jsonx.NewArray(id, reason))
	if b.failure != "" {
		return errors.New(b.failure)
	}
	return nil
}

func registryVector(c *testvec.Case) {
	switch str(c.Raw, "symbol") {
	case "getDumpStore":
		c.Check(GetDumpStore())
	case "getDumpBroker":
		c.Check(GetDumpBroker())
	case "DUMP_DISABLED_REASON":
		c.Check(DumpDisabledReason, nil)
	case "notifyDisabledBestEffort":
		b := &disabledBroker{failure: str(c.Raw, "broker"), calls: jsonx.NewArray()}
		if b.failure != "uninitialized" {
			InitDumpBroker(b)
			defer InitDumpBroker(nil)
		}
		logs := jsonx.NewArray()
		notifyDisabled(c.Context(), c.Arg(0).(string), c.Arg(1).(string), func(msg, key string, e error) {
			logs.Append(jsonx.NewArray(msg, key, testvec.ErrorOf(e)))
		})
		c.Diff("calls", c.Raw.Field("calls"), b.calls)
		c.Diff("logs", c.Raw.Field("logs"), logs)
		c.Check(jsonx.Undefined, nil)
	default:
		c.Fatal("unknown registry case")
	}
}

func captureVector(c *testvec.Case) {
	var data []byte
	if str(c.Raw, "symbol") == "decodeCapture" {
		data = c.Arg(0).([]byte)
	} else {
		up, _ := c.Arg(2).(*jsonx.Object)
		rec := contracts.DumpWriteRecord{Capture: writeCapture(c.Arg(0).(*jsonx.Object))}
		rec.Response.Headers = []contracts.DumpHeader{{Name: "Content-Type", Value: c.Arg(1).(string)}}
		rec.Response.Upstream = responseFrom(up)
		store := NewFileDumpStore(nil, nil)
		doc, _, err := store.storeCapture(c.Context(), "k", "R", "", rec, c.Arg(3).(string))
		if err != nil {
			c.CheckError(err)
			return
		}
		data, err = ReadStreamBytes(JSONToStream(doc))
		must(c, err)
		c.Diff("document", c.Raw.Field("result"), string(data))
	}
	doc, err := decodeCapture(data, "dump record R")
	c.CheckError(err)
	if err != nil {
		return
	}
	opened := obj(c.Raw, "opened")
	c.Diff("hasUpstream", opened.Field("hasUpstream"), doc.upstream != nil)
	for _, entry := range arr(opened, "render").All() {
		pair := entry.(*jsonx.Array)
		write := doc.renderCapture
		if pair.At(0) == "upstream" {
			write = doc.renderUpstream
		}
		output, err := ReadStreamBytes(render(write, nil))
		must(c, err)
		c.Diff(pair.At(0).(string), pair.At(1), string(output))
	}
}
