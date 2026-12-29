package openairesponses

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

type vectorStore struct {
	mu    sync.Mutex
	reads []string
}

func (s *vectorStore) Get(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	s.reads = append(s.reads, key)
	s.mu.Unlock()
	if text, ok := strings.CutPrefix(key, "text:"); ok {
		return []byte(text), nil
	}
	if data, ok := strings.CutPrefix(key, "base64:"); ok {
		return base64.StdEncoding.DecodeString(data)
	}
	return nil, nil
}
func (s *vectorStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	b, err := s.Get(ctx, key)
	if err != nil || b == nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func route(from composition.SourceProtocol, to composition.TargetProtocol) func(*testvec.Case) {
	return func(c *testvec.Case) {
		defer func() {
			if p := recover(); p != nil {
				c.Fatalf("route panic: %v\n%s", p, debug.Stack())
			}
		}()
		client := from
		if from.Name() == Source.Name() {
			client = source{fixedOptions()}
		}
		translate := composition.Compose(client, to)
		codec := &tt.HandleCodec{Handle: func(n int) string { return fmt.Sprintf("sidecar-%d", n) }, Payloads: map[string]any{}}
		options := testvec.Arg[*jsonx.Object](c, 1)
		seeds, _ := options.Array("sidecars")
		for _, entry := range seeds.All() {
			pair := entry.(*jsonx.Array)
			codec.Payloads[pair.At(0).(string)] = pair.At(1)
		}
		store := &vectorStore{}
		opts := composition.Options{SidecarCodec: codec, FileStore: store, Logger: slog.New(slog.DiscardHandler)}
		opts.FallbackMaxOutputTokens = options.Field("fallbackMaxOutputTokens")
		opts.FallbackMaxOutputTokensSet = opts.FallbackMaxOutputTokens != jsonx.Undefined
		opts.FallbackModel, _ = options.String("fallbackModel")
		run := func(payload *jsonx.Object) (*composition.Trip, *jsonx.Object, error) {
			trip, err := translate(c.Context(), payload, opts)
			if e, ok := errors.AsType[*shared.InputError](err); ok {
				return nil, failure(e), nil
			}
			if err != nil {
				return nil, nil, err
			}
			return trip, jsonx.NewObject(jsonx.M("type", "trip"), jsonx.M("target", trip.Target)), nil
		}
		trip, result, err := run(first(c))
		c.Check(result, err)
		if c.Raw.Has("blobReads") || len(store.reads) > 0 {
			c.Diff("blobReads", c.Raw.Field("blobReads"), store.reads)
		}
		if trip == nil {
			return
		}
		cases, _ := c.Raw.Array("errors")
		for _, v := range cases.All() {
			test := v.(*jsonx.Object)
			status, _ := jsonx.ReadSafeInteger(test.Field("status"))
			response, ok := trip.Error(int(status), c.Decode(test.Field("body")))
			value := jsonx.Undefined
			if ok {
				value = jsonx.NewObject(jsonx.M("status", num(response.Status)), jsonx.M("body", response.Body))
			}
			c.Diff("trip error", test.Field("result"), value)
		}
		if events, ok := c.Raw.Object("events"); ok {
			var stream trace
			frames := stream.frames(c.Decode(events.Field("frames")).(*testvec.Stream))
			stream.collect(trip.Events(frames))
			stream.check(c, events)
			encoded := jsonx.NewArray()
			for _, id := range codec.Encoded {
				encoded.Append(codec.Payloads[id])
			}
			c.Diff("sidecars", events.Field("sidecars"), encoded)
		}
		if next, ok := c.Raw.Object("next"); ok {
			_, actual, err := run(c.Decode(next.Field("payload")).(*jsonx.Object))
			if err != nil {
				c.Fatal(err)
			}
			c.Diff("next", next.Field("result"), actual)
		}
	}
}
