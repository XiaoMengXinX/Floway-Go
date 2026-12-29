package shared

import (
	"slices"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

func IsObject(v any) bool { _, ok := v.(*j.Object); return ok }

func RequireObject(v any, where string) (*j.Object, error) {
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("%s must be a JSON object", where)
	}
	return o, nil
}

func AllowedObject(v any, where string, keys []string) (*j.Object, error) {
	o, ok := v.(*j.Object)
	if !ok {
		return nil, j.TypeErrorf("%s must be a plain object", where)
	}
	for k := range o.All() {
		if !slices.Contains(keys, k) {
			return nil, j.TypeErrorf("%s has unexpected key '%s'", where, k)
		}
	}
	return o, nil
}

func RequireString(v any, where string) (string, error) {
	s, _ := v.(string)
	if s == "" {
		return "", j.TypeErrorf("%s must be a non-empty string", where)
	}
	return s, nil
}

func AssertStringOrNull(v any, where string) error {
	if s, _ := v.(string); v != nil && s == "" {
		return j.TypeErrorf("%s must be a non-empty string or null", where)
	}
	return nil
}

func OptionalString(v any, where string) (any, error) {
	if v == nil || v == j.Undefined || v == "" {
		return nil, nil
	}
	if _, ok := v.(string); !ok {
		return nil, j.TypeErrorf("%s must be a string when present", where)
	}
	return v, nil
}

func UnsafeKey(k string) bool { return k == "__proto__" || k == "constructor" || k == "prototype" }

var (
	stateKeys      = []string{"accounts"}
	credentialKeys = []string{"chatgptAccountId", "refresh_token", "state", "state_message", "state_updated_at", "openaiDeviceId", "accessToken", "quotaSnapshot"}
	tokenKeys      = []string{"token", "expiresAt", "refreshedAt", "planType", "planObservedAt"}
	bucketKeys     = []string{"fetchedAt", "data"}
)

func Account(o *j.Object) *j.Object {
	a, _ := o.Array("accounts")
	v, _ := a.At(0).(*j.Object)
	return v
}

func FindAccountIndex(o *j.Object, id any) int {
	a, _ := o.Array("accounts")
	for i, v := range a.All() {
		if v.(*j.Object).Field("chatgptAccountId") == id {
			return i
		}
	}
	return -1
}

func ReplaceAccount(state *j.Object, index int, patch *j.Object) *j.Object {
	a, _ := state.Array("accounts")
	next := a.ShallowCopy()
	if index >= 0 && index < a.Len() {
		c := a.At(index).(*j.Object).ShallowCopy()
		c.Assign(patch)
		next.Set(index, c)
	}
	return j.NewObject(j.M("accounts", next))
}

func SingleAccount(v any, path string, keys []string) (*j.Object, error) {
	o, err := AllowedObject(v, path, keys)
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
	return o, nil
}

func assertToken(v any, path string) error {
	o, err := AllowedObject(v, path, tokenKeys)
	if err != nil {
		return err
	}
	if _, err = RequireString(o.Field("token"), path+".token"); err != nil {
		return err
	}
	if raw := o.Field("expiresAt"); raw != nil {
		if _, ok := j.ReadFinite(raw); !ok || j.IsRawNumber(raw) {
			return j.TypeErrorf("%s.expiresAt must be a finite number or null", path)
		}
	}
	if _, err = RequireString(o.Field("refreshedAt"), path+".refreshedAt"); err != nil {
		return err
	}
	for _, k := range []string{"planType", "planObservedAt"} {
		if s, _ := o.String(k); o.Field(k) != j.Undefined && s == "" {
			return j.TypeErrorf("%s.%s must be a non-empty string when present", path, k)
		}
	}
	if o.Field("planObservedAt") != j.Undefined && o.Field("planType") == j.Undefined {
		return j.TypeErrorf("%s.planObservedAt requires planType", path)
	}
	return nil
}

func assertBucket(v any, path string) error {
	o, err := AllowedObject(v, path, bucketKeys)
	if err != nil {
		return err
	}
	fetchedAt := o.Field("fetchedAt")
	if _, ok := j.ReadFinite(fetchedAt); !ok || j.IsRawNumber(fetchedAt) {
		return j.TypeErrorf("%s.fetchedAt must be a finite number", path)
	}
	if !IsObject(o.Field("data")) && !j.IsRawNumber(o.Field("data")) {
		return j.TypeErrorf("%s.data must be a plain object", path)
	}
	return nil
}

func assertBuckets(v any, path string) error {
	o, ok := v.(*j.Object)
	if !ok {
		return j.TypeErrorf("%s must be a plain object", path)
	}
	for key, b := range o.All() {
		if key == "" || UnsafeKey(key) {
			return j.TypeErrorf("%s has invalid active limit key '%s'", path, key)
		}
		if err := assertBucket(b, path+"."+key); err != nil {
			return err
		}
	}
	return nil
}

func assertCredential(v any, path string) error {
	o, err := AllowedObject(v, path, credentialKeys)
	if err != nil {
		return err
	}
	for _, k := range []string{"chatgptAccountId", "refresh_token"} {
		if err := AssertStringOrNull(o.Field(k), path+"."+k); err != nil {
			return err
		}
	}
	switch s := o.Field("state"); s {
	case "active", "session_terminated", "refresh_failed":
	default:
		text, err := common.ToString(s)
		if err != nil {
			return err
		}
		return j.TypeErrorf("%s.state must be one of 'active' | 'session_terminated' | 'refresh_failed', got %s", path, text)
	}
	if _, ok := o.String("state_message"); !ok && o.Field("state_message") != j.Undefined {
		return j.TypeErrorf("%s.state_message must be a string when present", path)
	}
	if s, _ := o.String("state_updated_at"); s == "" {
		return j.TypeErrorf("%s.state_updated_at must be a non-empty ISO string", path)
	}
	if _, err := RequireString(o.Field("openaiDeviceId"), path+".openaiDeviceId"); err != nil {
		return err
	}
	if token := o.Field("accessToken"); token != nil && token != j.Undefined {
		if err := assertToken(token, path+".accessToken"); err != nil {
			return err
		}
	}
	if q := o.Field("quotaSnapshot"); q != nil && q != j.Undefined {
		return assertBuckets(q, path+".quotaSnapshot")
	}
	return nil
}

func AssertState(v any) error {
	const path = "ChatGPTUpstreamState"
	o, err := SingleAccount(v, path, stateKeys)
	if err != nil {
		return err
	}
	a, _ := o.Array("accounts")
	return assertCredential(a.At(0), path+".accounts[0]")
}

func ReadState(v any) (*j.Object, error) {
	if err := AssertState(v); err != nil {
		return nil, err
	}
	o := v.(*j.Object)
	a := Account(o)
	p := j.NewObject()
	for _, k := range []string{"accessToken", "quotaSnapshot"} {
		if a.Field(k) == j.Undefined {
			p.Set(k, nil)
		}
	}
	return ReplaceAccount(o, 0, p), nil
}
