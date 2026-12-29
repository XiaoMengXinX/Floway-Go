package openairesponses

import (
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	tv "github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/coretest"
)

func (s *scenario) observeDump(name string, args ...any) {
	key := strings.ToLower(name[:1]) + name[1:]
	switch name {
	case "Error":
		upstream := args[1].([]string)
		args = args[:1]
		if len(upstream) != 0 {
			args = append(args, upstream[0])
		}
	case "Frame", "UpstreamFrame":
		frame := asObj(args[0])
		var typ any
		if frame.Field("type") == "done" {
			typ = "[DONE]"
		} else {
			typ, _ = obj(frame, "event").Get("type")
		}
		args[0] = typ
	case "SetTTFTMS":
		key = "setTtftMs"
		if args[0].(*float64) == nil {
			args[0] = nil
		} else {
			args[0] = j.NewObject(j.M("$time", true))
		}
	case "SetUpstreamTargetAPI":
		key = "setUpstreamTargetApi"
	case "UpstreamAPIError":
		key = "upstreamApiError"
		args = []any{j.Int(int64(args[0].(int)))}
	case "Success":
		args[0] = args[0].(contracts.MeteredModelIdentity).Model
		if args[1].(*j.Object) == nil {
			args[1] = nil
		}
	case "Failed":
		if err, ok := args[0].(error); ok {
			args[0] = coretest.Value(err)
		}
	}
	row := j.NewArray("dump." + key)
	row.Append(args...)
	s.x.log(row)
}
func dumpTrace(rows *j.Array) *j.Array {
	out := j.NewArray()
	for _, v := range rows.All() {
		row := v.(*j.Array)
		if strings.HasPrefix(asString(row.At(0)), "dump.") {
			out.Append(row)
		}
	}
	return out
}

// Metering settles when the background drain reaches the upstream end, so its
// success row can interleave with foreground error frames in any order.
func splitDumpTrace(rows *j.Array) (events, success *j.Array) {
	events, success = j.NewArray(), j.NewArray()
	for _, v := range rows.All() {
		row := v.(*j.Array)
		if asString(row.At(0)) == "dump.success" {
			success.Append(row)
		} else {
			events.Append(row)
		}
	}
	return events, success
}

func TestSplitDumpTraceMeteringOrder(t *testing.T) {
	frameA := j.NewArray("dump.frame", "a")
	frameB := j.NewArray("dump.frame", "b")
	success := j.NewArray("dump.success", "gpt-test")
	wantEvents, wantSuccess := splitDumpTrace(j.NewArray(frameA, frameB, success))
	gotEvents, gotSuccess := splitDumpTrace(j.NewArray(frameA, success, frameB))
	if diff := tv.Diff(wantEvents, tv.AnyOrder(gotEvents)); diff != "" {
		t.Fatalf("frame order changed: %s", diff)
	}
	if diff := tv.Diff(wantSuccess, tv.AnyOrder(gotSuccess)); diff != "" {
		t.Fatalf("success row changed: %s", diff)
	}
	badEvents, _ := splitDumpTrace(j.NewArray(frameB, frameA, success))
	if tv.Diff(wantEvents, tv.AnyOrder(badEvents)) == "" {
		t.Fatal("reordered frames accepted")
	}
}
