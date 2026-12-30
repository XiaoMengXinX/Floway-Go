package repo

import (
	"errors"
	"reflect"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func runIdentity(c *testvec.Case) {
	v := c.Arg(0)
	text, _ := v.(string)
	switch symbol(c) {
	case "parseServerSecret":
		field, ok := c.Arg(1).(string)
		if !ok {
			field = "serverSecret"
		}
		c.Check(ParseServerSecret(text, field))
	case "groupNameKey":
		c.Check(GroupNameKey(text), nil)
	case "deriveServerSecretSubkey":
		c.Check(DeriveServerSecretSubkey(text, ServerSecretDomain(testvec.Arg[string](c, 1))))
	case "quantizeOpenAIResponsesRefreshedAt":
		c.Check(QuantizeOpenAIResponsesRefreshedAt(num(c, 0)))
	case "openaiResponsesStateCutoff":
		c.Check(OpenAIResponsesStateCutoff(num(c, 0), num(c, 1)))
	case "scopedOpenAIResponsesKey":
		c.Check(ScopedOpenAIResponsesKey(text, testvec.Arg[string](c, 1)), nil)
	case "compareOpenAIResponsesItemsByFreshness":
		c.Check(CompareOpenAIResponsesItemsByFreshness(convertArg[StoredOpenAIResponsesItem](v), convertArg[StoredOpenAIResponsesItem](c.Arg(1))), nil)
	case "cloneStoredOpenAIResponsesSnapshot":
		c.Check(jsonForm(reflect.ValueOf(convertArg[StoredOpenAIResponsesSnapshot](v).Clone())), nil)
	case "cloneStoredOpenAIResponsesItem":
		c.Check(testvec.AnyOrder(jsonForm(reflect.ValueOf(convertArg[StoredOpenAIResponsesItem](v).Clone()))), nil)
	case "proxyDialBackoffMaxShift":
		c.Check(ProxyDialBackoffMaxShift(convertArg[ProxyDialBackoffPolicy](v)), nil)
	default:
		c.Fatal(symbol(c))
	}
}

func runCodec(c *testvec.Case) {
	v := c.Arg(0)
	if set, ok := v.(*testvec.Set); ok {
		var err error
		v, err = NewStoredSet(set.Items...)
		if err != nil {
			c.Check(nil, err)
			return
		}
	}
	a, _ := v.(string)
	b, _ := c.Arg(1).(string)
	decoders := map[string]func(string, string) (jsonx.Value, error){
		"decodeAliasTargets": decodeAliasTargets, "decodeAnnouncedMetadata": decodeAnnouncedMetadata,
		"decodeUpstreamConfig": decodeUpstreamConfig, "decodeUpstreamState": decodeUpstreamState,
		"decodeUpstreamModel": decodeUpstreamModel, "decodeUpstreamManualModel": decodeUpstreamManualModel,
		"decodeUpstreamOptionOverrides": decodeUpstreamOptionOverrides, "decodeDisabledPublicModelIds": decodeDisabledPublicModelIDs,
		"decodeProxyFallbackList": decodeProxyFallbackList, "parseStoredJson": parseStoredJSON,
	}
	if fn, ok := decoders[symbol(c)]; ok {
		c.Check(fn(a, b))
		return
	}
	switch symbol(c) {
	case "canonicalizeStoredJson":
		c.Check(canonicalizeStoredJSON(v), nil)
	case "serializeStoredConfig":
		c.Check(serializeStoredConfig(v))
	case "serializeStoredState":
		state, err := serializeStoredState(v)
		c.Check(jsonForm(reflect.ValueOf(state)), err)
	case "encodeUpstreamManualModel", "encodeUpstreamModel":
		c.Check(encodeUpstreamModel(v.(*jsonx.Object)), nil)
	case "encodeAliasTargets", "encodeAnnouncedMetadata", "encodeOpenAIResponsesSnapshotItemIds":
		c.Check(encodeJSON(v), nil)
	case "decodeOpenAIResponsesSnapshotItemIds":
		c.Check(decodeSnapshotItemIDs(a, b, testvec.Arg[string](c, 2)))
	case "parseUpstreamKind":
		c.Check(parseUpstreamKind(a, b))
	case "parseUpstreamHue":
		c.Check(parseUpstreamHue(a, c.Arg(1)))
	default:
		c.Fatal(symbol(c))
	}
}

func TestStoredPluginEncodingFailure(t *testing.T) {
	failure := errors.New("plugin getter failed")
	invalid := jsonx.NewObject(jsonx.M("toJSON", jsonx.ToJSONFunc(func(jsonx.Value, string) (jsonx.Value, error) { return nil, failure })))
	if _, err := EqualStoredConfig(nil, invalid); !errors.Is(err, failure) {
		t.Fatalf("config comparison: %v", err)
	}
	for _, u := range []shared.UpstreamRecord{{Config: invalid}, {State: invalid}} {
		if _, err := serializeUpstream(&u); !errors.Is(err, failure) {
			t.Fatalf("stored record: %v", err)
		}
	}
}
