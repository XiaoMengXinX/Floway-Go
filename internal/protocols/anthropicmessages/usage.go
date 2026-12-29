package anthropicmessages

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

// UsageDeltaKeys are the usage members that a message_delta event reports.
var UsageDeltaKeys = []string{
	"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens",
	"output_tokens_details", "server_tool_use", "iterations", "fallback_credit",
}

// NewUsage returns the usage of a response with all required members, which are
// null except for the given counts.
func NewUsage(inputTokens, outputTokens jsonx.Value) *jsonx.Object {
	return jsonx.NewObject(
		jsonx.M("input_tokens", inputTokens),
		jsonx.M("output_tokens", outputTokens),
		jsonx.M("cache_creation", nil),
		jsonx.M("cache_creation_input_tokens", nil),
		jsonx.M("cache_read_input_tokens", nil),
		jsonx.M("inference_geo", nil),
		jsonx.M("output_tokens_details", nil),
		jsonx.M("server_tool_use", nil),
		jsonx.M("service_tier", nil),
	)
}

// UsageDelta reduces the usage of a response to the members of a message_delta
// event.
func UsageDelta(usage *jsonx.Object) *jsonx.Object {
	delta := jsonx.NewObject()
	for _, key := range []string{
		"input_tokens", "output_tokens", "cache_creation_input_tokens", "cache_read_input_tokens",
		"output_tokens_details", "server_tool_use",
	} {
		delta.Define(key, usage.Field(key))
	}
	for _, key := range []string{"iterations", "fallback_credit"} {
		delta.Set(key, usage.Field(key))
	}
	return delta
}

// UsageDeltaEx is [UsageDelta] plus the billing metadata that is present in
// usage. The official API reports it in message_start only.
func UsageDeltaEx(usage *jsonx.Object) *jsonx.Object {
	delta := UsageDelta(usage)
	for _, key := range []string{"cache_creation", "service_tier", "speed", "inference_geo"} {
		value := usage.Field(key)
		if value == nil {
			continue
		}
		if key != "speed" || value != jsonx.Undefined {
			delta.Define(key, value)
		}
	}
	return delta
}

// NewUsageSnapshot validates and normalizes usage for billing. In a snapshot all
// counts are safe integers, output_tokens is always there, and other members are
// missing rather than null. The exception is iterations, where null means that
// the upstream declared to have made none. A nil usage counts as no output.
func NewUsageSnapshot(usage *jsonx.Object) (*jsonx.Object, error) {
	if usage == nil {
		return jsonx.NewObject(jsonx.M("output_tokens", jsonx.Int(0))), nil
	}
	snapshot := jsonx.NewObject()
	if err := setCounts(snapshot, usage); err != nil {
		return nil, err
	}
	details, err := snapshotOutputDetails(usage)
	if err != nil {
		return nil, err
	}
	if creation := usage.Field("cache_creation"); present(creation) {
		if creation, err = snapshotCacheCreation(creation); err != nil {
			return nil, err
		}
		snapshot.Set("cache_creation", creation)
	}
	snapshot.Set("output_tokens_details", details)
	setPresent(snapshot, "service_tier", usage.Field("service_tier"))
	setPresent(snapshot, "speed", usage.Field("speed"))
	snapshot.Set("iterations", jsonx.Clone(usage.Field("iterations")))
	return snapshot, nil
}

// MergeUsageSnapshot returns the snapshot current updated by the usage of a
// message_delta event. Counts are cumulative, so they are replaced; members that
// delta lacks or has as null are kept, except that a null cache_creation, whether
// in delta or kept from current, is removed.
func MergeUsageSnapshot(current, delta *jsonx.Object) (*jsonx.Object, error) {
	creation := current.Field("cache_creation")
	if next := delta.Field("cache_creation"); next != jsonx.Undefined {
		creation = next
		if creation != nil {
			var err error
			if creation, err = snapshotCacheCreation(creation); err != nil {
				return nil, err
			}
		}
	}
	merged := current.ShallowCopy()
	merged.Delete("cache_creation") // it moves behind the other members
	setPresent(merged, "cache_creation", creation)
	setPresent(merged, "service_tier", delta.Field("service_tier"))
	setPresent(merged, "speed", delta.Field("speed"))
	if err := setCounts(merged, delta); err != nil {
		return nil, err
	}
	details, err := snapshotOutputDetails(delta)
	if err != nil {
		return nil, err
	}
	setPresent(merged, "output_tokens_details", details)
	setPresent(merged, "iterations", jsonx.Clone(delta.Field("iterations")))
	return merged, nil
}

// present reports whether a member exists and is not null.
func present(value jsonx.Value) bool { return value != nil && value != jsonx.Undefined }

func setPresent(target *jsonx.Object, key string, value jsonx.Value) {
	if present(value) {
		target.Set(key, value)
	}
}

// setCounts copies the token counts of usage, of which only output_tokens is
// required.
func setCounts(target, usage *jsonx.Object) error {
	output, err := jsonx.RequireNonNegativeSafeInteger(usage.Field("output_tokens"), "output_tokens")
	if err != nil {
		return err
	}
	target.Set("output_tokens", jsonx.Int(output))
	return setOptionalCounts(target, usage, "input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens")
}

func setOptionalCounts(target, source *jsonx.Object, keys ...string) error {
	for _, key := range keys {
		if value := source.Field(key); present(value) {
			count, err := jsonx.RequireNonNegativeSafeInteger(value, key)
			if err != nil {
				return err
			}
			target.Set(key, jsonx.Int(count))
		}
	}
	return nil
}

func snapshotCacheCreation(value jsonx.Value) (jsonx.Value, error) {
	creation, _ := value.(*jsonx.Object)
	snapshot := jsonx.NewObject()
	err := setOptionalCounts(snapshot, creation, "ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens")
	return snapshot, err
}

// snapshotOutputDetails returns Undefined unless usage has a thinking count.
func snapshotOutputDetails(usage *jsonx.Object) (jsonx.Value, error) {
	details, _ := usage.Object("output_tokens_details")
	snapshot := jsonx.NewObject()
	if err := setOptionalCounts(snapshot, details, "thinking_tokens"); err != nil {
		return nil, err
	}
	if snapshot.Len() == 0 {
		return jsonx.Undefined, nil
	}
	return snapshot, nil
}

// CacheWriteTokens divides cache creation tokens by the lifetime they are billed
// for.
type CacheWriteTokens struct{ FiveMinutes, OneHour int64 }

// SplitCacheCreationTokens reads cache_creation_input_tokens, the total, and
// cache_creation, its parts, from usage. Whatever is missing is derived from the
// rest, and contradictions are an error. Counts must not be null.
func SplitCacheCreationTokens(usage *jsonx.Object) (CacheWriteTokens, error) {
	total, hasTotal, err := optionalCount(usage, "cache_creation_input_tokens")
	if err != nil {
		return CacheWriteTokens{}, err
	}
	creation, _ := usage.Object("cache_creation")
	short, hasShort, err := optionalCount(creation, "ephemeral_5m_input_tokens")
	if err != nil {
		return CacheWriteTokens{}, err
	}
	long, hasLong, err := optionalCount(creation, "ephemeral_1h_input_tokens")
	if err != nil {
		return CacheWriteTokens{}, err
	}
	switch {
	case !hasTotal:
	case hasShort && hasLong:
		if short+long != total {
			return CacheWriteTokens{}, jsonx.RangeErrorf("cache creation TTL counts must sum to cache_creation_input_tokens")
		}
	case short > total || long > total:
		return CacheWriteTokens{}, jsonx.RangeErrorf("cache creation TTL counts exceed cache_creation_input_tokens")
	case hasShort:
		long = total - short
	default:
		short = total - long
	}
	return CacheWriteTokens{FiveMinutes: short, OneHour: long}, nil
}

func optionalCount(source *jsonx.Object, key string) (count int64, ok bool, err error) {
	value := source.Field(key)
	if value == jsonx.Undefined {
		return 0, false, nil
	}
	count, err = jsonx.RequireNonNegativeSafeInteger(value, key)
	return count, true, err
}
