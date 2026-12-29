package anthropicmessages

import (
	chat "github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/chatcommon"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/shared"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/pricing"
	wire "github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type completionTracker struct{ complete bool }

func (t *completionTracker) Observe(e *j.Object) {
	if e.Field("type") == "message_stop" || e.Field("type") == "error" {
		t.complete = true
	}
}

func (t *completionTracker) IsComplete() bool               { return t.complete }
func newTracker() chat.StreamCompletenessTracker[*j.Object] { return &completionTracker{} }

func billableUsage(u *j.Object) (*j.Object, error) {
	if !u.Has("input_tokens") && !u.Has("output_tokens") {
		return nil, nil
	}
	split, err := wire.SplitCacheCreationTokens(u)
	if err != nil {
		return nil, err
	}
	count := func(key string) j.Value { n, _ := j.ReadSafeInteger(u.Field(key)); return j.Int(n) }
	b := j.NewObject(j.M("input", count("input_tokens")),
		j.M("cacheRead", count("cache_read_input_tokens")),
		j.M("cacheWrite", j.Int(split.FiveMinutes)),
		j.M("cacheWrite1h", j.Int(split.OneHour)),
		j.M("output", count("output_tokens")))
	for _, k := range []string{"speed", "service_tier"} {
		if tier, ok := pricing.BillableServiceTier(str(u, k)); ok {
			b.Set("tier", tier)
			break
		}
	}
	return b, nil
}

type usageAccumulator struct {
	ctx                common.MeteringStreamUsageContext
	snapshot, billable *j.Object
}

func (a *usageAccumulator) Observe(v any) error {
	e := object(v)
	var err error
	switch e.Field("type") {
	case "message_start":
		rawMessage := e.Field("message")
		if rawMessage == nil {
			return j.TypeErrorf("Cannot read properties of null (reading 'usage')")
		}
		if rawMessage == j.Undefined {
			return j.TypeErrorf("Cannot read properties of undefined (reading 'usage')")
		}
		usage := j.Value(j.Undefined)
		if message, ok := rawMessage.(*j.Object); ok && message != nil {
			usage = message.Field("usage")
		}
		if usage == nil {
			return j.TypeErrorf("Cannot read properties of null (reading 'output_tokens')")
		}
		a.snapshot, err = wire.NewUsageSnapshot(object(usage))
	case "message_delta":
		if e.Field("usage") == j.Undefined {
			return nil
		}
		u, readErr := protocol.ReadableObject(e.Field("usage"), "cache_creation")
		if readErr != nil {
			return readErr
		}
		a.snapshot, err = wire.MergeUsageSnapshot(a.snapshot, u)
	default:
		return nil
	}
	if err != nil {
		return err
	}
	b, err := billableUsage(a.snapshot)
	if b != nil {
		a.billable = b
	}
	return err
}

func (a *usageAccumulator) Finish(status common.StreamUsageCompletionStatus) ([]common.UsageEntry, error) {
	if a.billable != nil {
		entry, err := common.UsageEntryFromTokenUsage(a.ctx.Identity, shared.TokenUsageFromBillableUsage(a.billable))
		return []common.UsageEntry{entry}, err
	}
	if status.CompletedNormally {
		return []common.UsageEntry{common.RequestOnlyUsageEntry(a.ctx.Identity)}, nil
	}
	return nil, nil
}

var usageOptions = common.MeteringUsageOptions{CreateStreamAccumulator: newUsageAccumulator}

func newUsageAccumulator(ctx common.MeteringStreamUsageContext) (common.StreamUsageAccumulator, error) {
	initial, err := wire.NewUsageSnapshot(nil)
	return &usageAccumulator{ctx: ctx, snapshot: initial}, err
}
