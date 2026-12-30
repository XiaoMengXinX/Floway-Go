package controlplane

import (
	"errors"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	cc "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/claudecode/shared"
	cp "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/controlplane"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func redactedAccount(a *j.Object) *j.Object {
	out := j.NewObject(j.M("accountUuid", a.Field("accountUuid")), j.M("tokenKind", a.Field("tokenKind")), j.M("state", a.Field("state")))
	if msg := a.Field("stateMessage"); msg != j.Undefined {
		out.Set("stateMessage", msg)
	}
	out.Set("stateUpdatedAt", a.Field("stateUpdatedAt"))
	out.Set("refreshTokenSet", cp.HasSecret(a.Field("refreshToken")))
	var access any
	if entry, ok := a.Object("accessToken"); ok {
		access = j.NewObject(j.M("expiresAt", entry.Field("expiresAt")), j.M("refreshedAt", entry.Field("refreshedAt")))
	}
	out.Set("accessToken", access)
	out.Set("quotaSnapshot", cp.CloneValue(a.Field("quotaSnapshot")))
	out.Set("usageProbeSnapshot", cp.CloneValue(a.Field("usageProbeSnapshot")))
	return out
}

func serializer(redact bool) cp.RecordSerializer {
	return cp.ObjectSerializer(func(base *j.Object, record *s.UpstreamRecord, _ []j.Value) (*j.Object, error) {
		if err := cc.AssertUpstreamRecord(record); err != nil {
			return nil, err
		}
		state, err := shared.ReadUpstreamState(record.State)
		if err != nil {
			return nil, err
		}
		out := base.ShallowCopy()
		out.Set("kind", cc.Kind)
		out.Set("config", cp.CloneValue(record.Config))
		if redact {
			out.Set("state", shared.ReplaceSoleAccount(state, redactedAccount))
		} else {
			out.Set("state", cp.CloneValue(state))
		}
		return out, nil
	})
}

var Registration = &cp.Registration{
	Kind: cc.Kind, Runtime: cc.Registration,
	CreateBodyFields: []z.Field{z.F("config", z.Unknown()), z.F("state", z.Unknown().ExactOptional())},
	NormalizeConfig: func(record *s.UpstreamRecord) (any, error) {
		if err := cc.AssertUpstreamRecord(record); err != nil {
			return nil, err
		}
		return record.Config, nil
	},
	MergeConfigPatch: func(any, any) (any, error) {
		return nil, errors.New("Use POST /api/upstreams/claude-code/oauth/exchange to update claude-code credentials")
	},
	ValidateCreateState: func(raw any) (any, error) { return shared.ReadUpstreamState(raw) },
	NormalizeImportState: func(raw any) (any, error) {
		if raw == nil || raw == j.Undefined {
			return nil, errors.New("claude-code upstream is missing state — re-export with current code")
		}
		return shared.ReadUpstreamState(raw)
	},
	SerializeRedacted: serializer(true), SerializeFull: serializer(false),
	SerializeBlueprint: func(base *j.Object) *j.Object {
		out := base.ShallowCopy()
		out.Set("kind", cc.Kind)
		out.Set("config", j.NewObject(j.M("accounts", j.NewArray())))
		out.Set("state", j.NewObject(j.M("accounts", j.NewArray())))
		return out
	},
	CreateRoutes: NewRoutes,
}
