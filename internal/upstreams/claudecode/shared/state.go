package shared

import (
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

var (
	stateKeys              = []string{"accounts"}
	credentialKeys         = []string{"accountUuid", "tokenKind", "refreshToken", "state", "stateMessage", "stateUpdatedAt", "accessToken", "quotaSnapshot", "usageProbeSnapshot"}
	accessTokenKeys        = []string{"token", "expiresAt", "refreshedAt"}
	quotaSnapshotKeys      = []string{"fetchedAt", "modelId", "data"}
	usageProbeSnapshotKeys = []string{"fetchedAt", "data"}
)

func recordObject(raw any) *j.Object {
	if n, ok := raw.(j.Number); ok && n.IsRaw() {
		return j.NewObject(j.M("rawJSON", n.String()))
	}
	o, _ := raw.(*j.Object)
	return o
}

func checkedObject(raw any, path string, allowed []string) (*j.Object, error) {
	o := recordObject(raw)
	if o == nil {
		return nil, j.TypeErrorf("%s must be a plain object", path)
	}
	for key := range o.All() {
		if !slices.Contains(allowed, key) {
			return nil, j.TypeErrorf("%s has unexpected key '%s'", path, key)
		}
	}
	return o, nil
}

func SingleAccount(raw any, path string, keys []string) (*j.Object, error) {
	o, err := checkedObject(raw, path, stateKeys)
	if err != nil {
		return nil, err
	}
	a, ok := o.Array("accounts")
	if !ok {
		return nil, j.TypeErrorf("%s.accounts must be an array", path)
	}
	if a.Len() != 1 {
		return nil, j.TypeErrorf("%s.accounts must hold exactly one account (got %d)", path, a.Len())
	}
	return checkedObject(a.At(0), path+".accounts[0]", keys)
}

func nonempty(raw any) bool { s, _ := raw.(string); return s != "" }
func InvalidEnum(path, expected string, raw any) error {
	text, err := common.ToString(raw)
	if err != nil {
		return err
	}
	return j.TypeErrorf("%s must be %s, got %s", path, expected, text)
}

func assertAccessToken(raw any, path string) error {
	o, err := checkedObject(raw, path, accessTokenKeys)
	if err != nil {
		return err
	}
	if !nonempty(o.Field("token")) {
		return j.TypeErrorf("%s.token must be a non-empty string", path)
	}
	if !isFiniteNumber(o.Field("expiresAt")) {
		return j.TypeErrorf("%s.expiresAt must be a finite number", path)
	}
	if !nonempty(o.Field("refreshedAt")) {
		return j.TypeErrorf("%s.refreshedAt must be a non-empty string", path)
	}
	return nil
}

func assertQuotaEntry(raw any, path string) error {
	o, err := checkedObject(raw, path, quotaSnapshotKeys)
	if err != nil {
		return err
	}
	if !isFiniteNumber(o.Field("fetchedAt")) {
		return j.TypeErrorf("%s.fetchedAt must be a finite number", path)
	}
	if id := o.Field("modelId"); id != j.Undefined && !nonempty(id) {
		return j.TypeErrorf("%s.modelId must be a non-empty string", path)
	}
	return AssertQuotaSnapshot(o.Field("data"), path+".data")
}

func assertProbeEntry(raw any, path string) error {
	o, err := checkedObject(raw, path, usageProbeSnapshotKeys)
	if err != nil {
		return err
	}
	if !isFiniteNumber(o.Field("fetchedAt")) {
		return j.TypeErrorf("%s.fetchedAt must be a finite number", path)
	}
	if !isRecord(o.Field("data")) {
		return j.TypeErrorf("%s.data must be a plain object", path)
	}
	return nil
}

func assertCredential(a *j.Object) error {
	const path = "ClaudeCodeUpstreamState.accounts[0]"
	if !nonempty(a.Field("accountUuid")) {
		return j.TypeErrorf(path + ".accountUuid must be a non-empty string")
	}
	switch kind := a.Field("tokenKind"); kind {
	case "oauth":
		if !nonempty(a.Field("refreshToken")) {
			return j.TypeErrorf(path + ".refreshToken must be a non-empty string for oauth")
		}
	case "setup-token":
		if a.Field("refreshToken") != nil {
			return j.TypeErrorf(path + ".refreshToken must be null for setup-token")
		}
	default:
		return InvalidEnum(path+".tokenKind", "one of 'oauth' | 'setup-token'", kind)
	}
	switch state := a.Field("state"); state {
	case "active":
		if a.Field("stateMessage") != j.Undefined {
			return j.TypeErrorf(path + ".stateMessage must be absent on active state")
		}
	case "session_terminated", "refresh_failed":
		if !nonempty(a.Field("stateMessage")) {
			return j.TypeErrorf(path + ".stateMessage must be a non-empty string on terminal state")
		}
	default:
		return InvalidEnum(path+".state", "one of 'active' | 'session_terminated' | 'refresh_failed'", state)
	}
	if !nonempty(a.Field("stateUpdatedAt")) {
		return j.TypeErrorf(path + ".stateUpdatedAt must be a non-empty ISO string")
	}
	for _, entry := range []struct {
		key   string
		check func(any, string) error
	}{
		{"accessToken", assertAccessToken}, {"quotaSnapshot", assertQuotaEntry}, {"usageProbeSnapshot", assertProbeEntry},
	} {
		if v := a.Field(entry.key); v != nil {
			if err := entry.check(v, path+"."+entry.key); err != nil {
				return err
			}
		}
	}
	return nil
}

func AssertUpstreamState(raw any) error {
	a, err := SingleAccount(raw, "ClaudeCodeUpstreamState", credentialKeys)
	if err != nil {
		return err
	}
	return assertCredential(a)
}

func ReadUpstreamState(raw any) (*j.Object, error) {
	if err := AssertUpstreamState(raw); err != nil {
		return nil, err
	}
	return raw.(*j.Object), nil
}

func Account(state *j.Object) *j.Object {
	a, _ := state.Array("accounts")
	return a.At(0).(*j.Object)
}

func ReplaceSoleAccount(state *j.Object, patch func(*j.Object) *j.Object) *j.Object {
	next := state.ShallowCopy()
	next.Set("accounts", j.NewArray(patch(Account(state))))
	return next
}
