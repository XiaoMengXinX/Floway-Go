package repo

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func init() {
	for _, name := range []string{"$bytePattern", "$base64Pattern"} {
		scenarioMarkers[name] = func(_ *testvec.Decoder, m *jsonx.Object) (any, error) {
			p := convertArg[struct{ Length, Mul, Add int }](m.Field(name))
			b := make([]byte, p.Length)
			for i := range b {
				b[i] = byte(i*p.Mul + p.Add)
			}
			if name == "$base64Pattern" {
				return base64.StdEncoding.EncodeToString(b), nil
			}
			return b, nil
		}
	}
	scenarioMarkers["$hexChain"] = func(_ *testvec.Decoder, m *jsonx.Object) (any, error) {
		p := convertArg[struct {
			Seed  string
			Count int
		}](m.Field("$hexChain"))
		var out strings.Builder
		for i := range p.Count {
			out.WriteString(sha256Hex([]byte(fmt.Sprintf("%s:%d", p.Seed, i))))
		}
		return out.String(), nil
	}
	scenarioMarkers["$lazyText"] = func(d *testvec.Decoder, m *jsonx.Object) (any, error) {
		a, err := d.Decode(m.Field("$lazyText"))
		if err != nil {
			return nil, err
		}
		var chunks []jsonx.LazyChunk
		for _, v := range a.(*jsonx.Array).All() {
			if text, ok := v.(string); ok {
				chunks = append(chunks, jsonx.InlineChunk(text))
				continue
			}
			obj, _ := v.(*jsonx.Object).Object("blob")
			b, err := testvec.BlobRef(obj)
			if err != nil {
				return nil, err
			}
			chunks = append(chunks, jsonx.BlobChunk(b))
		}
		return jsonx.NewText(chunks...), nil
	}
	for _, key := range []string{lazyTextSentinel, escapedObjectSentinel} {
		scenarioMarkers[key] = func(d *testvec.Decoder, m *jsonx.Object) (any, error) {
			o := jsonx.NewObject()
			for k, v := range m.All() {
				d.Consume(k)
				y, err := d.Decode(v)
				if err != nil {
					return nil, err
				}
				o.Set(k, y)
			}
			return o, nil
		}
	}
	scenarioMarkers["$payloadV3"] = func(d *testvec.Decoder, m *jsonx.Object) (any, error) {
		want, err := d.Decode(m.Field("$payloadV3"))
		if err != nil {
			return nil, err
		}
		return matcher(func(got any) string {
			raw, ok := got.(string)
			if !ok {
				return fmt.Sprintf("expected descriptor, got %T", got)
			}
			desc, err := parseDescriptor("test", raw)
			if desc == nil || err != nil {
				return fmt.Sprintf("bad descriptor: %v", err)
			}
			actual := jsonx.NewObject(jsonx.M("storage", desc.storage))
			if desc.storage == "inline" {
				data, err := base64.StdEncoding.DecodeString(desc.payload)
				if err != nil || sha256Hex(data) != desc.sha {
					return "invalid inline payload hash or base64"
				}
				text, err := ungzipToString(data)
				if err != nil {
					return err.Error()
				}
				actual.Set("skeleton", text)
			}
			return testvec.Diff(want, actual)
		}), nil
	}
	scenarioMarkers["$gunzip"] = func(d *testvec.Decoder, m *jsonx.Object) (any, error) {
		want, err := d.Decode(m.Field("$gunzip"))
		return matcher(func(v any) string {
			text, err := ungzipToString(v.([]byte))
			if err != nil {
				return err.Error()
			}
			return testvec.Diff(want, text)
		}), err
	}
}

func symbol(c *testvec.Case) string      { v, _ := c.Raw.String("symbol"); return v }
func num(c *testvec.Case, i int) float64 { return testvec.Arg[jsonx.Number](c, i).Float64() }

func runPayload(c *testvec.Case) {
	ctx := context.Background()
	files := &memoryFiles{files: map[string][]byte{}}
	inputs, _ := c.Raw.Object("files")
	for k, v := range inputs.All() {
		files.files[k] = c.Decode(v).([]byte)
	}
	id := testvec.Arg[string](c, 0)
	if symbol(c) == "parseStoredOpenAIResponsesPayload" {
		got, err := parseStoredPayload(ctx, id, testvec.Arg[string](c, 1), convertArg[*string](c.Arg(2)), files)
		c.Check(got, err)
		return
	}
	s := &scenario{Case: c}
	random, _ := c.Raw.Array("random")
	for _, v := range random.All() {
		s.random = append(s.random, must(hex.DecodeString(v.(string)))...)
	}
	h := must(newResponsesHasher(testvec.Arg[string](c, 3)))
	item := StoredOpenAIResponsesItem{ID: id, APIKeyID: testvec.Arg[string](c, 1), Payload: testvec.Arg[*jsonx.Object](c, 2)}
	p, err := (&database{random: s}).preparePayload(ctx, item, h, files)
	if len(s.random) != 0 {
		c.Errorf("%d unused random bytes", len(s.random))
	}
	if err != nil {
		c.Check(nil, err)
		return
	}
	if c.Raw.Field("writeError") == true {
		c.Check(nil, p.write(ctx, files))
		return
	}
	blobs := jsonx.NewArray()
	for _, b := range p.blobs {
		kind := "upload"
		if b.SourceFileKey != nil {
			kind = "copy"
		}
		entry := jsonx.NewObject(jsonx.M("kind", kind), jsonx.M("blobIndex", jsonx.Int(int64(b.BlobIndex))), jsonx.M("fileKey", b.FileKey))
		if b.SourceFileKey != nil {
			entry.Set("sourceFileKey", *b.SourceFileKey)
		} else {
			entry.Set("body", b.Body)
		}
		blobs.Append(entry)
	}
	var file any
	if p.file != nil {
		file = jsonx.NewObject(jsonx.M("key", anonymousHash(p.file.Key)))
		if sha256Hex(p.file.Body) != p.sha256 || !strings.Contains(p.file.Key, p.sha256) {
			c.Fatal("skeleton hash mismatch")
		}
	}
	c.Check(jsonx.NewObject(jsonx.M("payloadJson", p.payloadJSON), jsonx.M("file", file), jsonx.M("blobs", blobs)), nil)
	if err = p.write(ctx, files); err != nil {
		c.Fatal(err)
	}
	parsed, err := parseStoredPayload(ctx, id, p.payloadJSON, p.fileKey(), files)
	if err != nil {
		c.Fatal(err)
	}
	c.Diff("parsed", c.Raw.Field("parsed"), parsed)
	plain, err := jsonx.UnspillAll(ctx, parsed, files, nil)
	if err != nil {
		c.Fatal(err)
	}
	c.Diff("unspilled", c.Raw.Field("unspilled"), plain)
}

func runHash(c *testvec.Case) {
	if symbol(c) == "validateStoredOpenAIResponsesBlobHash" {
		c.Check(jsonx.Undefined, validateStoredBlobHash(testvec.Arg[string](c, 0), int64(num(c, 1))))
		return
	}
	h, err := newResponsesHasher(testvec.Arg[string](c, 0))
	if err != nil {
		c.Check(nil, err)
		return
	}
	v := c.Arg(1)
	switch strings.TrimPrefix(symbol(c), "createInternalOpenAIResponsesHasher.") {
	case "hashValue":
		c.Check(h.HashValue(v))
	case "digestBytes":
		c.Check(h.key.HashBytes(v.([]byte)).HashHex(), nil)
	case "digestText":
		c.Check(h.key.HashString(v.(string)).HashHex(), nil)
	case "assertSameItem":
		c.Check(jsonx.Undefined, h.AssertSameItem(convertArg[StoredOpenAIResponsesItem](v), convertArg[StoredOpenAIResponsesItem](c.Arg(2))))
	case "createIncrementalByteHasher":
		stream := h.NewStream(nil).(*hashStream)
		for _, x := range v.(*jsonx.Array).All() {
			if text, ok := x.(string); ok {
				err = stream.WriteUTF8(text)
			} else {
				err = stream.WriteBytes(x.([]byte))
			}
			if err != nil {
				c.Fatal(err)
			}
		}
		checkpoint := stream.Checkpoint()
		resumed, spliced := h.NewStream(checkpoint), h.NewStream(nil)
		if err := spliced.WriteCheckpoint(checkpoint); err != nil {
			c.Fatal(err)
		}
		if err := spliced.WriteBytes([]byte("!")); err != nil {
			c.Fatal(err)
		}
		if err := resumed.WriteBytes([]byte("!")); err != nil {
			c.Fatal(err)
		}
		c.Check(jsonx.NewObject(jsonx.M("finalize", stream.Finalize()), jsonx.M("fromCheckpoint", h.Finalize(checkpoint)), jsonx.M("resumed", resumed.Finalize()), jsonx.M("spliced", spliced.Finalize())), nil)
	default:
		c.Fatal(symbol(c))
	}
}
