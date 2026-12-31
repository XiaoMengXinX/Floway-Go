package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

func callVoid(_ any, err error) {
	if err != nil {
		panic(err)
	}
}

// These adapters run in native stages, outside the JS turn that provided the overlay.
type jsAttempt struct{ o *jsonx.Object }

func (a jsAttempt) Arm()    { callVoid(syncMethod(a.o, "arm")) }
func (a jsAttempt) Disarm() { callVoid(syncMethod(a.o, "disarm")) }
func (a jsAttempt) ForegroundAborted() bool {
	return mustValue[bool](syncMethod(a.o, "foregroundAborted"))
}

type jsImage struct{ o *jsonx.Object }

func (i jsImage) CompressToWebP(ctx context.Context, b []byte, s *platform.ImageSize) ([]byte, error) {
	var size any
	if s != nil {
		size = object("width", s.Width, "height", s.Height)
	}
	v, err := method(ctx, i.o, "compressToWebp", b, size)
	if err != nil {
		return nil, err
	}
	data, ok := v.([]byte)
	if !ok {
		return nil, jsonx.TypeErrorf("compressToWebp must return bytes")
	}
	return data, nil
}

type jsSessions struct{ o *jsonx.Object }

func (s jsSessions) PrefixHasher() openairesponses.Hasher {
	return &jsHasher{context.Background(), obj(s.o, "prefixHasher")}
}
func (s jsSessions) LookupLongestPrefix(ctx context.Context, id string, hashes []string, now float64) (*core.ResponsesSessionRecord, error) {
	v, err := method(ctx, s.o, "lookupLongestPrefix", id, hashes, now)
	if err != nil || v == nil {
		return nil, err
	}
	o := asObject(v)
	expires, _ := jsonx.ReadFinite(o.Field("expiresAt"))
	return &core.ResponsesSessionRecord{UpstreamID: id, PrefixHash: textField(o, "prefixHash"), ResponseID: textField(o, "responseId"), ExpiresAt: expires}, nil
}
func (s jsSessions) Upsert(ctx context.Context, r core.ResponsesSessionRecord) error {
	_, err := method(ctx, s.o, "upsert", object("upstreamId", r.UpstreamID, "prefixHash", r.PrefixHash, "responseId", r.ResponseID, "parentPrefixHash", nullable(r.ParentPrefixHash), "expiresAt", r.ExpiresAt))
	return err
}
func (s jsSessions) DeleteAncestors(ctx context.Context, id, hash string) (int, error) {
	v, err := method(ctx, s.o, "deleteAncestors", id, hash)
	if err != nil {
		return 0, err
	}
	return integer(v), nil
}

type jsInterrupt struct{ o *jsonx.Object }

func (i jsInterrupt) Register(handler core.InterruptHandler) func() {
	off := mustValue[*Function](syncMethod(i.o, "register", callback(func(ctx context.Context, a []any) (any, error) {
		o := asObject(a[0])
		notify := func(key string) func() { return func() { go func() { _, _ = syncMethod(o, key) }() } }
		handler(core.InterruptCallbacks{OnAccepted: notify("onAccepted"), OnRejected: notify("onRejected")})
		return jsonx.Undefined, nil
	})))
	return func() { callVoid(CallSync(context.Background(), off, jsonx.Undefined)) }
}

type jsRecorder struct{ o *jsonx.Object }

func jsCapture(fn *Function) core.Capture {
	return func(r core.CaptureRequest) core.CaptureRecorder {
		var open any
		var body any = jsonx.Undefined
		if r.Stream != nil {
			open = callback(func(context.Context, []any) (any, error) {
				return streamReader(context.Background(), r.Stream.Open()), nil
			})
		} else if r.Bytes != nil {
			body = r.Bytes
		}
		input := object("upstreamId", r.UpstreamID, "method", r.Method, "url", r.URL, "headers", headerArray(r.Headers), "body", body)
		return jsRecorder{mustValue[*jsonx.Object](CallSync(context.Background(), fn, jsonx.Undefined, input, open))}
	}
}
func (r jsRecorder) RecordResponse(h core.ResponseHead) {
	callVoid(syncMethod(r.o, "recordResponse", headObject(h)))
}
func (r jsRecorder) RecordChunk(b []byte) { callVoid(syncMethod(r.o, "recordChunk", b)) }
func (r jsRecorder) Finish()              { callVoid(syncMethod(r.o, "finish")) }
func (r jsRecorder) Fail(err error)       { callVoid(syncMethod(r.o, "fail", err)) }
func (r jsRecorder) Cancel(err error)     { callVoid(syncMethod(r.o, "cancel", err)) }
