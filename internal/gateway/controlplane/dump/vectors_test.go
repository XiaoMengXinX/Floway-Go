package cpdump_test

import (
	"context"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{}
	for _, file := range []string{"listRecords", "readRecord", "stream"} {
		handlers[file] = func(c *testvec.Case) {
			s := cptest.New(c)
			broker := &scriptedBroker{c: c, s: s}
			s.Bindings.DumpStore = dump.NewFileDumpStoreWithClock(s.DB, s.Bindings.FileStore, s.Now)
			s.Bindings.DumpBroker = broker
			s.Stream = broker.serve
			cpdump.Register(s.Mux, cpdump.Deps{Repo: s.Repo, Resolvers: s.Resolvers})
			s.Run(c)
			if broker.ctx != nil && broker.ctx.Err() == nil {
				c.Error("subscription still active after handler returned")
			}
		}
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}

type scriptedBroker struct {
	c             *testvec.Case
	s             *cptest.Scenario
	ctx           context.Context
	cancel        context.CancelFunc
	key           string
	script        *j.Array
	next, pending int
	recorder      *httptest.ResponseRecorder
	yield         func(contracts.DumpMetadata, error) bool
}

func (b *scriptedBroker) serve(h http.Handler, r *http.Request, script *j.Array) *http.Response {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	b.cancel = cancel
	b.recorder = httptest.NewRecorder()
	b.script = script
	b.next, b.pending = 0, 0
	h.ServeHTTP(b.recorder, r.WithContext(ctx))
	for b.next < script.Len() {
		op := script.At(b.next).(*j.Object)
		if !op.Has("read") {
			b.c.Fatalf("stream ended before operation %d", b.next)
		}
		b.read(op, true)
		b.next++
	}
	if b.recorder.Body.Len() != 0 {
		b.c.Error("unread events", b.recorder.Body.String())
	}
	return b.recorder.Result()
}

func (b *scriptedBroker) read(op *j.Object, ended bool) {
	got := "<idle>"
	for b.recorder.Body.Len() > 0 {
		frame, _, found := strings.Cut(b.recorder.Body.String(), "\n\n")
		if !found {
			b.c.Fatal("incomplete event")
		}
		frame = string(b.recorder.Body.Next(len(frame) + 2))
		// A read which returned idle is still pending on the stream reader.
		if b.pending > 0 {
			b.pending--
			continue
		}
		got = frame
		break
	}
	if got == "<idle>" {
		if ended {
			got = "<end>"
		} else {
			b.pending++
		}
	}
	b.c.Diff("SSE read", op.Field("read"), got)
}

func (b *scriptedBroker) Publish(ctx context.Context, key string, meta contracts.DumpMetadata) error {
	frame, err := dump.DumpCodec.Encode(meta)
	if err != nil {
		return err
	}
	b.publishRaw(key, frame)
	return nil
}

func (b *scriptedBroker) publishRaw(key, frame string) {
	if b.key != key {
		return
	}
	if !b.yield(dump.DumpCodec.Decode(frame)) {
		b.yield = nil
	}
}

func (b *scriptedBroker) CloseChannel(ctx context.Context, key, reason string) error {
	b.s.Trace("broker.closeChannel", key, reason)
	if b.key == key {
		b.yield = nil
	}
	return nil
}

func (b *scriptedBroker) Subscribe(ctx context.Context, key string) iter.Seq2[contracts.DumpMetadata, error] {
	b.ctx, b.key = ctx, key
	return func(yield func(contracts.DumpMetadata, error) bool) {
		b.yield = yield
		for b.next < b.script.Len() && b.yield != nil {
			value := b.script.At(b.next)
			b.next++
			if value == "abort" {
				b.cancel()
				if ctx.Err() == nil {
					b.c.Error("client abort did not cancel subscription")
				}
				return
			}
			op := value.(*j.Object)
			channel, _ := op.String("channel")
			switch {
			case op.Has("read"):
				b.read(op, false)
			case op.Has("publish"):
				if err := b.Publish(ctx, channel, op.Field("publish").(*j.Object)); err != nil {
					b.c.Fatal(err)
				}
			case op.Has("publishRaw"):
				b.publishRaw(channel, op.Field("publishRaw").(string))
			case op.Has("close"):
				b.CloseChannel(ctx, op.Field("close").(string), dump.DumpDisabledReason)
			default:
				b.c.Fatalf("unknown stream operation %v", op)
			}
		}
	}
}
