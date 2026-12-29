package dump

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

type StoredBody struct {
	Type string
	Open OpenBody
}

type WireRecord struct {
	Capture                         *CaptureFrame
	Meta                            contracts.DumpMetadata
	RequestHeaders, ResponseHeaders []contracts.DumpHeader
	Request, Response, Upstream     *StoredBody
}

func emptyBody() (io.ReadCloser, error) { return BytesToStream(nil), nil }

func (o *output) renderStoredBody(body *StoredBody, contentType string) {
	if o.err != nil {
		return
	}
	if body != nil && body.Type == "events" {
		o.text(`{"type":"stream","events":`)
		if o.err != nil {
			return
		}
		o.err = readBody(o.ctx, body.Open, func(src io.Reader) error {
			o.copy(src)
			return o.err
		})
	} else {
		o.text(`{"type":"bytes","body":`)
		open := emptyBody
		if body != nil {
			open = body.Open
		}
		o.openBody(open, contentType)
	}
	o.text("}")
}

func RenderDumpRecordWire(input WireRecord) io.ReadCloser {
	return render(input.write, input.close)
}

func (in WireRecord) close() {
	if in.Capture != nil {
		in.Capture.Cancel()
	}
}

func (in WireRecord) write(o *output) {
	o.text("{")
	if in.Capture != nil {
		o.text(`"capture":`)
		in.Capture.renderCapture(o)
		o.text(",")
	}
	o.text(`"meta":`)
	o.json(in.Meta)
	o.text(`,"request":{"method":`)
	o.json(in.Meta.Field("method"))
	o.text(`,"path":`)
	o.json(in.Meta.Field("path"))
	o.text(`,"headers":`)
	o.json(headerValues(in.RequestHeaders))
	o.text(`,"body":`)
	open := emptyBody
	if in.Request != nil {
		open = in.Request.Open
	}
	o.openBody(open, ContentTypeOf(in.RequestHeaders))
	o.text(`},"response":{"status":`)
	o.json(in.Meta.Field("status"))
	o.text(`,"headers":`)
	o.json(headerValues(in.ResponseHeaders))
	o.text(`,"body":`)
	if in.ResponseHeaders == nil {
		o.text(`{"type":"none"}`)
	} else {
		o.renderStoredBody(in.Response, ContentTypeOf(in.ResponseHeaders))
	}
	if in.Capture != nil && in.Capture.HasUpstream() {
		o.text(`,"upstream":`)
		in.Capture.renderUpstream(o)
	} else if in.Upstream != nil {
		o.text(`,"upstream":{"status":null,"headers":[],"body":`)
		o.renderStoredBody(in.Upstream, "")
		o.text("}")
	}
	o.text("}}")
}

func (s *FileDumpStore) OpenWireStream(ctx context.Context, keyID, id string) (io.ReadCloser, error) {
	var r metadataRow
	var request string
	var response *string
	var desc [3]*string
	row := s.db.QueryRowContext(ctx, metaColumns+`,d.request_headers_json,d.response_headers_json,
 d.request_body_descriptor,d.response_body_descriptor,d.response_upstream_body_descriptor`+visible+" AND d.id=?", keyID, s.now(), id)
	err := row.Scan(&r.id, &r.meta, &r.upstreamID, &r.name, &r.kind, &r.hue, &request, &response, &desc[0], &desc[1], &desc[2])
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, sqldb.AsError(err)
	}
	meta, err := r.decode()
	if err != nil {
		return nil, err
	}
	in := WireRecord{Meta: meta}
	label := "dump record " + id
	ctx, cancel := context.WithCancel(ctx)
	cleanup := sync.OnceFunc(func() { cancel(); in.close() })
	for i, target := range []**StoredBody{&in.Request, &in.Response, &in.Upstream} {
		if desc[i] == nil {
			continue
		}
		d, err := DecodeDumpBodyDescriptor(*desc[i], label+labels[i]+" body descriptor")
		if err != nil {
			cleanup()
			return nil, err
		}
		key, _ := d.String("key")
		kind, _ := d.String("type")
		*target = &StoredBody{Type: kind, Open: func() (io.ReadCloser, error) { return fetchBodyStream(ctx, s.files, key) }}
	}
	if in.Upstream != nil && in.Upstream.Type == "capture" {
		stream, err := in.Upstream.Open()
		if err != nil {
			cleanup()
			return nil, err
		}
		in.Upstream = nil
		in.Capture, err = OpenCaptureFrame(stream)
		if err != nil {
			cleanup()
			return nil, err
		}
	}
	headers, err := DecodeDumpHeaders(request, label+" request headers")
	if err != nil {
		cleanup()
		return nil, err
	}
	in.RequestHeaders = headerPairs(headers)
	if response != nil {
		headers, err = DecodeDumpHeaders(*response, label+" response headers")
		if err != nil {
			cleanup()
			return nil, err
		}
		in.ResponseHeaders = headerPairs(headers)
	}
	return render(in.write, cleanup), nil
}
