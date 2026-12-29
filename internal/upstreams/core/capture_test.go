package core_test

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

type replaySource struct {
	chunks  *jsonx.Array
	events  *eventLog
	release chan struct{}
	opens   int
}

func (s *replaySource) ContentLength() int64 {
	var length int
	for _, v := range s.chunks.All() {
		length += len(str(v)) + len(str(raw(v).Field("wait")))
	}
	return int64(length)
}
func (s *replaySource) Open(ctx context.Context) (io.ReadCloser, error) {
	n := s.opens
	s.opens++
	s.events.add("source.open", n)
	return newScriptReader(s.chunks, s.release, func() { s.events.add("source.cancel", n, cancelReason(ctx)) }), nil
}

func cancelReason(ctx context.Context) error {
	err := context.Cause(ctx)
	if err == context.Canceled || err == io.EOF {
		return nil
	}
	return err
}

type scriptReader struct {
	chunks   *jsonx.Array
	next     int
	release  <-chan struct{}
	closed   chan struct{}
	end      sync.Once
	onCancel func()
}

func newScriptReader(chunks *jsonx.Array, release <-chan struct{}, onCancel func()) *scriptReader {
	return &scriptReader{chunks: chunks, release: release, closed: make(chan struct{}), onCancel: onCancel}
}
func (r *scriptReader) Close() error {
	r.end.Do(func() { r.onCancel(); close(r.closed) })
	return nil
}
func (r *scriptReader) Read(p []byte) (int, error) {
	if r.next == r.chunks.Len() {
		r.end.Do(func() { close(r.closed) })
		return 0, io.EOF
	}
	part := r.chunks.At(r.next)
	r.next++
	if message, ok := raw(part).String("error"); ok {
		r.end.Do(func() { close(r.closed) })
		return 0, errors.New(message)
	}
	if raw(part).Field("hang") == true {
		<-r.closed
		return 0, io.EOF
	}
	if text, ok := raw(part).String("wait"); ok {
		select {
		case <-r.closed:
			return 0, io.EOF
		case <-r.release:
			part = text
		}
	}
	if data, ok := part.([]byte); ok {
		return copy(p, data), nil
	}
	return copy(p, str(part)), nil
}

type recorder struct{ *eventLog }

func (r recorder) RecordResponse(head core.ResponseHead) { r.add("recorder.recordResponse", head) }
func (r recorder) RecordChunk(chunk []byte)              { r.add("recorder.recordChunk", chunk) }
func (r recorder) Cancel(reason error)                   { r.add("recorder.cancel", reason) }
func (r recorder) Fail(err error)                        { r.add("recorder.fail", err) }
func (r recorder) Finish()                               { r.add("recorder.finish") }

func captureVector(c *testvec.Case) {
	opts := raw(c.Arg(0))
	steps := testvec.Arg[*jsonx.Array](c, 1)
	synctest.Test(c.TB.(*testing.T), func(t *testing.T) {
		var events eventLog
		chunks, _ := opts.Array("chunks")
		source := &replaySource{chunks: chunks, events: &events, release: make(chan struct{})}
		readers := map[string]io.ReadCloser{}
		defer func() {
			for _, reader := range readers {
				reader.Close()
			}
		}()
		var stream *core.CaptureStream
		var capture core.Capture
		if mode := opts.Field("capture"); mode != "none" {
			capture = func(req core.CaptureRequest) core.CaptureRecorder {
				stream = req.Stream
				if mode == "locked" {
					readers["capture"] = stream.Open()
				}
				return recorder{&events}
			}
		}
		request := core.BeginCaptureForTest(t.Context(), capture, core.CaptureRequest{}, source)
		wire := core.WireForTest(request)
		if wire.ContentLength() != source.ContentLength() {
			t.Fatal("wire content length changed")
		}
		var response core.CaptureRecorder
		read := func(name string, r io.Reader) {
			var buf [32]byte
			n, err := r.Read(buf[:])
			switch err {
			case io.EOF:
				events.add(name, "done")
			case nil:
				events.add(name, string(buf[:n]))
			default:
				events.add(name, "error", err)
			}
		}
		results := jsonx.NewArray()
		for _, step := range steps.All() {
			action, arg := str(step), ""
			if pair, ok := step.(*jsonx.Array); ok {
				action = str(pair.At(0))
				arg = str(pair.At(1))
			}
			switch action {
			case "readCapture":
				if readers["capture"] == nil {
					readers["capture"] = stream.Open()
				}
				go read("capture", readers["capture"])
			case "openWire":
				r, err := wire.Open(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				readers[arg] = r
			case "readWire":
				go read(arg, readers[arg])
			case "cancelWire":
				readers[arg].Close()
			case "releaseSource":
				close(source.release)
			case "cancelCapture":
				readers["capture"].(interface{ CloseWithError(error) error }).CloseWithError(errors.New("capture gone"))
			case "respond":
				response = core.RespondForTest(request, core.ResponseHead{Status: 200})
			case "response.finish":
				response.Finish()
			case "response.cancel":
				response.Cancel(thrown("r"))
			case "response.fail":
				response.Fail(thrown("r"))
			case "abort":
				core.AbortForTest(request, thrown("r"))
			case "fail":
				core.FailForTest(request, thrown("r"))
			case "failBodySource":
				core.FailSourceForTest(request, errors.New("bad blob"))
			case "completeWithoutUpload":
				core.CompleteForTest(request, core.ResponseHead{Status: 403}, []byte(arg))
			default:
				t.Fatal(action)
			}
			row := jsonx.NewArray(step)
			row.Append(events.take()...)
			results.Append(row)
		}
		coretest.CheckSteps(c, results)
	})
}
