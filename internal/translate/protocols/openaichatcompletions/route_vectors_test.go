package openaichatcompletions

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

type vectorStore struct{ reads []string }

func (s *vectorStore) Get(_ context.Context, key string) ([]byte, error) {
	s.reads = append(s.reads, key)
	kind, data, _ := strings.Cut(key, ":")
	switch kind {
	case "text":
		return []byte(data), nil
	case "base64":
		return base64.StdEncoding.DecodeString(data)
	default:
		return nil, fmt.Errorf("unknown blob %q", key)
	}
}

func (s *vectorStore) GetStream(ctx context.Context, key string) (io.ReadCloser, error) {
	data, err := s.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func routeVector(source composition.SourceProtocol, target composition.TargetProtocol) func(*testvec.Case) {
	translate := composition.Compose(source, target)
	return func(c *testvec.Case) {
		raw := object(c.Arg(1))
		store := &vectorStore{}
		codec := &tt.HandleCodec{Handle: func(n int) string { return fmt.Sprintf("sidecar-%d", n) }, Payloads: map[string]any{}}
		for _, pair := range array(raw.Field("sidecars")).All() {
			codec.Payloads[array(pair).At(0).(string)] = array(pair).At(1)
		}
		opts := composition.Options{SidecarCodec: codec, FileStore: store, Logger: slog.New(slog.DiscardHandler)}
		opts.FallbackMaxOutputTokens = raw.Field("fallbackMaxOutputTokens")
		opts.FallbackMaxOutputTokensSet = opts.FallbackMaxOutputTokens != jsonx.Undefined
		opts.FallbackModel, _ = raw.String("fallbackModel")
		request := func(payload, scenario *jsonx.Object) *composition.Trip {
			trip, err := translate(c.Context(), payload, opts)
			var result any
			var input *shared.InputError
			if errors.As(err, &input) {
				result = inputFailure(input)
				err = nil
			} else if err == nil {
				result = jsonx.NewObject(jsonx.M("type", "trip"), jsonx.M("target", trip.Target))
			}
			if scenario.Has("error") {
				if err == nil {
					c.Error("expected translation error")
				} else {
					c.Diff("error", jsonx.NewObject(jsonx.M("$error", scenario.Field("error"))), testvec.ErrorOf(err))
				}
			} else if err != nil {
				c.Errorf("unexpected translation error: %v", err)
			} else {
				c.Diff("request", scenario.Field("result"), result)
			}
			return trip
		}
		trip := request(object(c.Arg(0)), c.Raw)
		if c.Raw.Has("blobReads") {
			c.Diff("blobReads", c.Raw.Field("blobReads"), store.reads)
		}
		if trip == nil {
			return
		}
		for _, raw := range array(c.Raw.Field("errors")).All() {
			test := object(raw)
			status, _ := jsonx.ReadSafeInteger(test.Field("status"))
			response, ok := trip.Error(int(status), c.Decode(test.Field("body")))
			var value any = jsonx.Undefined
			if ok {
				value = jsonx.NewObject(jsonx.M("status", response.Status), jsonx.M("body", response.Body))
			}
			c.Diff("trip.Error", test.Field("result"), value)
		}
		if events, ok := c.Raw.Object("events"); ok {
			var trace streamTrace
			trace.consume(trip.Events(trace.frames(c.Decode(events.Field("frames")).(*testvec.Stream))))
			trace.check(c, events)
			encoded := jsonx.NewArray()
			for _, key := range codec.Encoded {
				encoded.Append(codec.Payloads[key])
			}
			c.Diff("sidecars", events.Field("sidecars"), encoded)
		}
		if next, ok := c.Raw.Object("next"); ok {
			request(object(c.Decode(next.Field("payload"))), next)
		}
	}
}
