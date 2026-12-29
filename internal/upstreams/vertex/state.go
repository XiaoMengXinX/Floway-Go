package vertex

import "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

var allowedStateKeys = map[string]bool{"accessToken": true}
var allowedTokenKeys = map[string]bool{"token": true, "expiresAt": true}

func stateObject(raw jsonx.Value, label string, allowed map[string]bool) (*jsonx.Object, error) {
	if jsonx.IsRawNumber(raw) {
		return nil, jsonx.TypeErrorf("%s has unexpected key 'rawJSON'", label)
	}
	o, ok := raw.(*jsonx.Object)
	if !ok {
		return nil, jsonx.TypeErrorf("%s must be a plain object", label)
	}
	for key := range o.All() {
		if !allowed[key] {
			return nil, jsonx.TypeErrorf("%s has unexpected key '%s'", label, key)
		}
	}
	return o, nil
}

type AccessTokenEntry struct {
	Token     string
	ExpiresAt float64
}

func readAccessTokenEntry(raw jsonx.Value) (*AccessTokenEntry, error) {
	if raw == nil {
		return nil, nil
	}
	o, err := stateObject(raw, "VertexUpstreamState.accessToken", allowedTokenKeys)
	if err != nil {
		return nil, err
	}
	token, _ := o.String("token")
	if token == "" {
		return nil, jsonx.TypeErrorf("VertexUpstreamState.accessToken.token must be a non-empty string")
	}
	expiry := o.Field("expiresAt")
	expiresAt, ok := jsonx.ReadFinite(expiry)
	if !ok || jsonx.IsRawNumber(expiry) {
		return nil, jsonx.TypeErrorf("VertexUpstreamState.accessToken.expiresAt must be a finite number")
	}
	return &AccessTokenEntry{token, expiresAt}, nil
}

type UpstreamState struct{ AccessToken *AccessTokenEntry }

func ReadUpstreamState(raw jsonx.Value) (UpstreamState, error) {
	if raw == nil {
		return UpstreamState{}, nil
	}
	o, err := stateObject(raw, "VertexUpstreamState", allowedStateKeys)
	if err != nil {
		return UpstreamState{}, err
	}
	entry, err := readAccessTokenEntry(o.Field("accessToken"))
	return UpstreamState{entry}, err
}

func (s UpstreamState) Value() *jsonx.Object {
	var entry jsonx.Value
	if e := s.AccessToken; e != nil {
		entry = jsonx.NewObject(jsonx.M("token", e.Token), jsonx.M("expiresAt", jsonx.Float(e.ExpiresAt)))
	}
	return jsonx.NewObject(jsonx.M("accessToken", entry))
}
