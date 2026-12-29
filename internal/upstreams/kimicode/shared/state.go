package shared

import j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"

func optionalString(v any, path string) (any, error) {
	if v == nil || v == j.Undefined {
		return nil, nil
	}
	return String(v, path, true)
}

func optionalNumber(v any, path string) (any, error) {
	if v == nil || v == j.Undefined {
		return nil, nil
	}
	return Number(v, path)
}

func readPhone(v any, persisted bool) (any, error) {
	if v == nil || !persisted && v == j.Undefined {
		return nil, nil
	}
	const path = "Kimi Code account.phone"
	o, err := Object(v, path)
	if err != nil {
		return nil, err
	}
	code := "country_code"
	if persisted {
		code = "countryCode"
	}
	get := func(key string) (string, error) {
		raw := o.Field(key)
		if !persisted && (raw == nil || raw == j.Undefined) {
			return "", nil
		}
		return String(raw, path+"."+key, true)
	}
	c, err := get(code)
	if err != nil {
		return nil, err
	}
	n, err := get("number")
	if err != nil {
		return nil, err
	}
	if !persisted && c == "" && n == "" {
		return nil, nil
	}
	return j.NewObject(j.M("countryCode", c), j.M("number", n)), nil
}

func ReadAccount(v any) (*j.Object, error) { return readAccount(v, false) }

func readAccount(v any, persisted bool) (*j.Object, error) {
	path := "Kimi Code /me"
	if persisted {
		path = "Kimi Code account"
	}
	body, err := Object(v, path)
	if err != nil {
		return nil, err
	}
	account := j.NewObject()
	for _, f := range []struct{ key, wire string }{
		{"userId", "user_id"}, {"globalId", "global_id"}, {"nickname", "nickname"}, {"status", "status"}, {"region", "region"},
		{"userLevel", "user_level"}, {"userLevelName", "user_level_name"}, {"domain", "domain"}, {"domainName", "domain_name"},
		{"goodsVersion", "goods_version"}, {"username", "username"}, {"email", "email"}, {"bio", "bio"}, {"avatar", "avatar"},
		{"phone", "phone"}, {"createdTime", "created_time"}, {"lastLoginTime", "last_login_time"},
	} {
		key := f.wire
		if persisted {
			key = f.key
		}
		p := path + "." + key
		raw := body.Field(key)
		missing := !persisted && (raw == nil || raw == j.Undefined)
		var value any
		switch f.key {
		case "userId":
			value, err = String(raw, p, false)
		case "nickname", "status", "region", "userLevelName", "domainName":
			if missing {
				raw = ""
			}
			value, err = String(raw, p, true)
		case "userLevel", "domain":
			if missing {
				raw = j.Int(0)
			}
			value, err = Number(raw, p)
		case "goodsVersion":
			value, err = optionalNumber(raw, p)
		case "phone":
			value, err = readPhone(raw, persisted)
		default:
			value, err = optionalString(raw, p)
		}
		if err != nil {
			return nil, err
		}
		account.Set(f.key, value)
	}
	return account, nil
}

func readProbe(v any, usage bool) (any, error) {
	if v == nil {
		return nil, nil
	}
	probe, err := Object(v, "Kimi Code probe")
	if err != nil {
		return nil, err
	}
	var obs *j.Object
	if raw := probe.Field("observation"); raw != nil {
		obs, err = Object(raw, "Kimi Code observation")
		if err != nil {
			return nil, err
		}
	}
	message := probe.Field("error")
	if _, ok := message.(string); !ok && message != nil {
		return nil, j.TypeErrorf("Kimi Code probe.error must be a string or null")
	}
	at, err := Number(probe.Field("attemptedAt"), "Kimi Code probe.attemptedAt")
	if err != nil {
		return nil, err
	}
	var observation any
	if obs != nil {
		fetched, err := Number(obs.Field("fetchedAt"), "Kimi Code observation.fetchedAt")
		if err != nil {
			return nil, err
		}
		data := obs.Field("data")
		if usage {
			_, err = ReadUsage(data)
		} else {
			data, err = readAccount(data, true)
		}
		if err != nil {
			return nil, err
		}
		observation = j.NewObject(j.M("fetchedAt", fetched), j.M("data", data))
	}
	return j.NewObject(j.M("attemptedAt", at), j.M("observation", observation), j.M("error", message)), nil
}

func ReadUpstreamState(v any) (*j.Object, error) {
	state := j.NewObject(j.M("usageProbe", nil), j.M("accountProbe", nil))
	if v == nil {
		return state, nil
	}
	body, err := Object(v, "Kimi Code state")
	if err != nil {
		return nil, err
	}
	for key := range body.All() {
		if !state.Has(key) {
			return nil, j.TypeErrorf("Kimi Code state has unexpected key %s", key)
		}
	}
	for _, key := range state.Keys() {
		p, err := readProbe(body.Field(key), key == "usageProbe")
		if err != nil {
			return nil, err
		}
		state.Set(key, p)
	}
	return state, nil
}
