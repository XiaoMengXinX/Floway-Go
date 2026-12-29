package anthropicmessages

import (
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/composition"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/roundtrip"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
	tt "github.com/XiaoMengXinX/Floway-Go/internal/translate/translatetest"
)

type deterministicSource struct{ source }

func (deterministicSource) WriteEvents(_ *jsonx.Object, records composition.Records, turns roundtrip.TurnWriter, _ composition.Options) composition.Frames {
	return writeEvents(records, turns, eventOptions{generateID: func(prefix wire.IDPrefix) string { return string(prefix) + "_0102030405060708090a0b0c" }})
}

func testCompose(target composition.TargetProtocol) func(*testvec.Case) {
	translate := composition.Compose(deterministicSource{}, target)
	return func(c *testvec.Case) {
		name, _ := c.Raw.String("name")
		hash := sha256.Sum256([]byte(name))
		codec := &tt.HandleCodec{Payloads: map[string]jsonx.Value{}, Handle: func(n int) string { return fmt.Sprintf("sc-%x-%d", hash[:3], n) }}
		seeds, _ := c.Field("sidecars").(*jsonx.Object)
		for key, value := range seeds.All() {
			codec.Payloads[key] = value
		}
		var probe streamProbe
		opts := targetOptions(c.Arg(1))
		opts.SidecarCodec = codec
		opts.Logger = probe.logger()
		opts.FileStore = tt.NewStore(c)
		trip, err := translate(c.Context(), testvec.Arg[*jsonx.Object](c, 0), opts)
		var input *shared.InputError
		if errors.As(err, &input) {
			result := jsonx.NewObject(jsonx.M("type", "input-error"), jsonx.M("message", input.Message))
			if input.Param != nil {
				result.Set("param", *input.Param)
			}
			if input.Code != nil {
				result.Set("code", *input.Code)
			}
			c.Check(result, nil)
			return
		}
		if err != nil {
			c.Check(nil, err)
			return
		}
		c.Check(jsonx.NewObject(jsonx.M("type", "trip"), jsonx.M("target", trip.Target)), nil)
		cases, _ := c.Raw.Array("errors")
		for _, item := range cases.All() {
			test := item.(*jsonx.Object)
			args := c.Decode(test.Field("args")).(*jsonx.Array)
			status, _ := jsonx.ReadSafeInteger(args.At(0))
			response, ok := trip.Error(int(status), args.At(1))
			var got any = jsonx.Undefined
			if ok {
				got = jsonx.NewObject(jsonx.M("status", jsonx.Int(int64(response.Status))), jsonx.M("body", response.Body))
			}
			c.Diff("error response", test.Field("result"), got)
		}
		stream, ok := c.Raw.Object("stream")
		if !ok {
			return
		}
		frames := probe.frames(c.Decode(stream.Field("input")).(*testvec.Stream))
		for frame, err := range trip.Events(frames) {
			if err != nil {
				probe.out.Err = testvec.ErrorOf(err)
				break
			}
			if frame.Done {
				c.Fatal("unexpected done frame")
			}
			probe.out.Items = append(probe.out.Items, jsonx.NewObject(jsonx.M("type", "event"), jsonx.M("event", frame.Event)))
		}
		probe.check(c, stream)
		encoded := jsonx.NewObject()
		for _, handle := range codec.Encoded {
			encoded.Set(handle, codec.Payloads[handle])
		}
		c.Diff("encodedSidecars", stream.Field("encodedSidecars"), encoded)
	}
}
