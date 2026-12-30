package hosts

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	gwruntime "github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

func TestMultipartChunks(t *testing.T) {
	const ct = `multipart/form-data; BOUNDARY="a\"b "`
	const delim = "--a\"b"
	value := "hi" + delim + "\n" + delim + "!\r\n" + delim + strings.Repeat(" ", 1025) + "\nend"
	raw := []byte("preamble\n" + delim + strings.Repeat(" ", 1024) + "\nContent-Disposition: form-data; name*=UTF-8'en'%61; name=b; filename*=UTF-8''%E5%9B%BE.png; filename=x\n\n" + value + "\r\n" + delim + "\r\nContent-Disposition: form-data; name=a\r\n\r\n\ufeff🙂\n" + delim + "--epilogue")
	want := ParseMultipartBytes(raw, ct)
	if len(want) != 2 || want[0].Name != "a" || want[0].File == nil || want[0].File.Name != "图.png" || string(want[0].File.Bytes) != value || want[1].Value != "🙂" {
		t.Fatalf("%+v", want)
	}
	for _, size := range []int{1, 2, 3, 4, 5, 6, 7, 32, 1024} {
		p, err := newMultipartParser(t.Context(), ct)
		if err != nil {
			t.Fatal(err)
		}
		for chunk := range slices.Chunk(raw, size) {
			if err = p.Feed(chunk); err != nil {
				t.Fatal(err)
			}
		}
		got, err := p.Finish()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("size %d: %+v %v", size, got, err)
		}
	}
}

func TestMultipartLimits(t *testing.T) {
	const ct = "multipart/form-data; boundary=b"
	const header = "Content-Disposition: form-data; name=a\nX:"
	for _, size := range []int{65536, 65537} {
		p, _ := newMultipartParser(t.Context(), ct)
		err := p.Feed([]byte("--b\n" + header + strings.Repeat("x", size-len(header)-2) + "\n\nbody\n--b--"))
		if size == 65536 && err != nil || size > 65536 && (err == nil || err.Error() != "Multipart part header block exceeds maximum size") {
			t.Fatal(size, err)
		}
	}
	ctx, cancel := context.WithCancelCause(t.Context())
	p, _ := newMultipartParser(ctx, ct)
	if err := p.Feed([]byte("--b--")); err != nil {
		t.Fatal(err)
	}
	reason := errors.New("stop")
	cancel(reason)
	if p.Feed(nil) != reason {
		t.Fatal("ignored cancellation")
	}
	if _, err := p.Finish(); err != reason {
		t.Fatal(err)
	}
}

func TestMultipartInboundPack(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(migrations.Apply(ctx, db, migrations.Files))
	files := &inboundPackFiles{data: make(map[string][]byte)}
	storage := repo.New(db, repo.Options{FileStore: files})
	check(storage.SiteSettings.Save(ctx, repo.SiteSettings{OffloadLargeRequestFields: new(true)}))
	const ct = "multipart/form-data; boundary=b"
	const file = "--b\nContent-Disposition: form-data; name=x; filename=\"\"\n\n"
	const field = "--b\nContent-Disposition: form-data; name=y\n\n"
	data := strings.Repeat("a", 128<<10)
	raw := file + data[:len(data)-1] + "\n" + file + data + "\n" + field + data + "\n" + field + data[:len(data)-1] + "\xe2\n--b--"
	for _, tc := range []struct {
		name, raw      string
		declared       int64
		spill, invalid bool
	}{
		{"small", raw, -1, false, false},
		{"declared", raw, 4 << 20, true, false},
		{"threshold", raw + strings.Repeat(".", offloadBodyThreshold-len(raw)), -1, true, false},
		{"truncated", raw[:len(raw)-2], 4 << 20, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &inboundOffload{bindings: &gwruntime.Bindings{Repo: storage, FileStore: files}, auth: &common.GatewayAuth{APIKey: &repo.APIKey{ID: "test"}}}
			r := httptest.NewRequestWithContext(ctx, "POST", "/", strings.NewReader(tc.raw))
			r.Header.Set("Content-Type", ct)
			r.ContentLength = tc.declared
			count := len(files.uploads)
			body, e := o.readRequestBody(r, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer o.discard(ctx, nil)
			if (len(files.uploads) == count+1) != tc.spill {
				t.Fatal(files.uploads)
			}
			if tc.invalid {
				if body.Kind != common.BodyInvalidMultipart || o.pack != nil || len(files.data) != 0 || len(files.deleted) != len(files.uploads) {
					t.Fatal(body.Kind, files.deleted)
				}
				return
			}
			if len(body.Parts) != 4 || len(body.Parts[0].File.Bytes) != len(data)-1 || body.Parts[2].Value != data {
				t.Fatal(body.Kind, len(body.Parts))
			}
			for i, pos := range []int{1, 3} {
				f := body.Parts[pos].File
				if !tc.spill {
					if len(f.Bytes) != len(data) || o.pack != nil {
						t.Fatal("unexpected spill")
					}
					continue
				}
				if f.Lazy == nil || f.Lazy.ByteLength != 128<<10 || f.Bytes != nil {
					t.Fatal("expected lazy file")
				}
				blob := f.Lazy.Base64.Chunks()[0].Blob
				if blob.Encoding != jsonx.BlobBase64Binary || blob.TextHashPresent || blob.TextByteLength != 174764 || blob.JSONEscapedByteLength != 174764 || blob.RawByteLength != 128<<10 || !strings.HasSuffix(blob.FileKey, []string{"/0.bin", "/1.bin"}[i]) {
					t.Fatal(blob)
				}
				end, e := o.pack.GetRange(ctx, blob.FileKey, 128<<10-1, 5)
				if e != nil || string(end) != []string{"a", "\xe2"}[i] {
					t.Fatal(end, e)
				}
			}
		})
	}
}

func TestMultipartCancelUpload(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	files := &inboundPackFiles{data: make(map[string][]byte)}
	pack, err := platform.NewPackFileStore(files, virtualRoot+"test/", func(context.Context) (string, error) { return "test.pack", nil })
	if err != nil {
		t.Fatal(err)
	}
	defer pack.Close(nil)
	p, _ := newMultipartParser(ctx, "multipart/form-data; boundary=b")
	p.offload = &inboundOffload{pack: pack, id: "test"}
	if err = p.Feed([]byte("--b\nContent-Disposition: form-data; name=f; filename=x\n\n" + strings.Repeat("x", 128<<10))); err != nil {
		t.Fatal(err)
	}
	if pack.PackFileKey() != "test.pack" {
		t.Fatal("upload did not start at threshold")
	}
	reason := errors.New("cancel upload")
	cancel(reason)
	if err = p.Feed(nil); err != reason {
		t.Fatal(err)
	}
	pack.Close(reason)
	if !files.failed {
		t.Fatal("unfinished upload committed")
	}
}
