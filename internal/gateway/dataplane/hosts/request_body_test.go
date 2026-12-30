package hosts

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

func TestInboundBodyClassification(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, raw string
		kind                   common.InboundBodyKind
		value                  any
	}{
		{"empty", "", "", common.BodyNone, nil},
		{"empty multipart", "multipart/form-data", "", common.BodyNone, nil},
		{"missing boundary", "multipart/form-data", "{}", common.BodyInvalidMultipart, nil},
		{"whitespace", "", " \r\n\u00a0", common.BodyInvalidJSON, nil},
		{"invalid byte", "", "\"\xff\"", common.BodyInvalidJSON, nil},
		{"incomplete rune", "", "true\xf0\x9f", common.BodyInvalidJSON, nil},
		{"trailing value", "", "1 2", common.BodyInvalidJSON, nil},
		{"syntax", "", "[", common.BodyInvalidJSON, nil},
		{"null", "", "null", common.BodyJSON, nil},
		{"array", "text/plain", "[true]", common.BodyJSON, jsonx.NewArray(true)},
		{"split BOM and emoji", "application/octet-stream", "\ufeff\u00a0\"🙂\"\ufeff", common.BodyJSON, "🙂"},
		{"large integer", "", "9007199254740993", common.BodyJSON, jsonx.Int(9007199254740993)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.NewReader(tc.raw)
			r := httptest.NewRequest("POST", "/", iotest.OneByteReader(src))
			r.Header.Set("Content-Type", tc.contentType)
			for _, b := range []common.HTTPRequestBody{ParseHTTPRequestBody([]byte(tc.raw), tc.contentType), readRequestBody(r, nil)} {
				if b.Kind != tc.kind || !jsonx.Equal(b.Value, tc.value) || b.Parts != nil {
					t.Fatalf("unexpected body %+v", b)
				}
			}
			if src.Len() != 0 {
				t.Fatal("stream not consumed")
			}
		})
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Body = nil
	if got := readRequestBody(r, nil); got.Kind != common.BodyNone {
		t.Fatal(got)
	}
}

func TestInboundMultipartParts(t *testing.T) {
	const raw = "--b\r\nContent-Disposition: form-data; name=f\r\nContent-Type: application/json\r\n\r\n{}\r\n" +
		"--b\r\nContent-Disposition: form-data; name=f\r\n\r\n\xff\r\n--b--\r\n"
	r := httptest.NewRequest("POST", "/", strings.NewReader(raw))
	r.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	b := readRequestBody(r, nil)
	if b.Kind != common.BodyMultipart || len(b.Parts) != 2 {
		t.Fatal(b)
	}
	field, upload := b.Parts[0], b.Parts[1]
	if field.Name != "f" || field.Value != "{}" || field.File != nil || field.ContentType == nil || *field.ContentType != "application/json" {
		t.Fatal(field)
	}
	if upload.Name != "f" || upload.ContentType != nil || upload.File == nil || upload.File.Name != "" || upload.File.MediaType != "application/octet-stream" || string(upload.File.Bytes) != "\xff" {
		t.Fatal(upload)
	}
}

func TestInboundInvalidUTF8Capture(t *testing.T) {
	var a archive
	d, err := dump.NewDumpAccumulator(t.Context(), "key", dump.RequestSnapshot{Method: "POST", Path: "/"}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: &a, Broker: &a})
	if err != nil {
		t.Fatal(err)
	}
	const raw = "\"bad\xffprefix\" trailing"
	r := httptest.NewRequest("POST", "/", iotest.OneByteReader(strings.NewReader(raw)))
	r.Header.Set("Content-Type", "application/json")
	if got := readRequestBody(r, d); got.Kind != common.BodyInvalidJSON {
		t.Fatal(got)
	}
	if err := d.WriteCaptured(t.Context(), dump.ResponseSnapshot{}); err != nil {
		t.Fatal(err)
	}
	record := a.writes[0]
	if record.Meta.Field("requestBytes") != jsonx.Int(int64(len(raw))) || record.Request.Body.Kind != "bytes" || record.Request.Body.Encoding != "base64" || string(record.Request.Body.Bytes) != raw {
		t.Fatal(record.Meta, record.Request.Body)
	}
}

func TestInboundReadFailure(t *testing.T) {
	for _, ct := range []string{"application/json", "multipart/form-data; boundary=b"} {
		t.Run(ct, func(t *testing.T) {
			var a archive
			d, err := dump.NewDumpAccumulator(t.Context(), "key", dump.RequestSnapshot{Method: "POST", Path: "/"}, nil, time.Now().UnixMilli(), dump.AccumulatorOptions{Store: &a, Broker: &a})
			if err != nil {
				t.Fatal(err)
			}
			failure := errors.New("   upload\n\t" + strings.Repeat("🙂", 300))
			r := httptest.NewRequest("POST", "/", io.MultiReader(strings.NewReader("true"), iotest.ErrReader(failure)))
			r.Header.Set("Content-Type", ct)
			if got := readRequestBody(r, d); got.Kind != common.BodyNone {
				t.Fatal(got)
			}
			if err := d.WriteCaptured(t.Context(), dump.ResponseSnapshot{}); err != nil {
				t.Fatal(err)
			}
			record := a.writes[0]
			detail, ok := record.Meta.Object("error")
			if !ok || detail.Field("kind") != "failed" || detail.Field("reason") != "upload "+strings.Repeat("🙂", 245)+"…" || record.Meta.Field("requestBytes") != jsonx.Int(0) || record.Request.Body.Kind != "bytes" || len(record.Request.Body.Bytes) != 0 {
				t.Fatal(record.Meta, record.Request.Body)
			}
		})
	}
}

func readRequestBody(r *http.Request, d *dump.DumpAccumulator) common.HTTPRequestBody {
	b, err := (&inboundOffload{}).readRequestBody(r, d)
	if err != nil {
		panic(err)
	}
	return b
}

func TestMultipartCaptureAfterSyntaxError(t *testing.T) {
	var a archive
	d, err := dump.NewDumpAccumulator(t.Context(), "key", dump.RequestSnapshot{}, nil, 0, dump.AccumulatorOptions{Store: &a, Broker: &a})
	if err != nil {
		t.Fatal(err)
	}
	const first = "--b\n\n"
	const last = "payload\n--b--epilogue"
	r := httptest.NewRequest("POST", "/", io.MultiReader(strings.NewReader(first), strings.NewReader(last)))
	r.Header.Set("Content-Type", "multipart/form-data")
	r.ContentLength = offloadBodyThreshold
	if got := readRequestBody(r, d); got.Kind != common.BodyInvalidMultipart {
		t.Fatal(got.Kind)
	}
	if err = d.WriteCaptured(t.Context(), dump.ResponseSnapshot{}); err != nil {
		t.Fatal(err)
	}
	if len(a.chunks) != 2 || string(a.writes[0].Request.Body.Bytes) != first+last || a.writes[0].Request.Body.Encoding != "base64" {
		t.Fatal(a.chunks, a.writes[0].Request.Body)
	}
}
