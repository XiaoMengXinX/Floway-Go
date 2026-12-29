package chatgpt

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/chatgpt/shared"
	s "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

const Kind = "chatgpt"

var identityKeys = []string{"email", "chatgptAccountId", "chatgptUserId", "planType"}
var configKeys = []string{"accounts"}

func ParseConfig(v any) (*j.Object, error) {
	const path = "ChatGPTUpstreamConfig"
	o, err := shared.SingleAccount(v, path, configKeys)
	if err != nil {
		return nil, err
	}
	a, _ := o.Array("accounts")
	account, err := shared.AllowedObject(a.At(0), path+".accounts[0]", identityKeys)
	if err != nil {
		return nil, err
	}
	for _, k := range identityKeys {
		if err := shared.AssertStringOrNull(account.Field(k), path+".accounts[0]."+k); err != nil {
			return nil, err
		}
	}
	return o, nil
}

var ConfigFromSnapshot = s.NewSnapshotConfigReader(Kind, ParseConfig)

func AssertRecord(record *s.UpstreamRecord) error {
	if record.Kind != Kind {
		return j.TypeErrorf("Expected upstream kind 'chatgpt', got '%s'", record.Kind)
	}
	_, err := ParseConfig(record.Config)
	return err
}

func PatchIdentityMetadata(current *j.Object, raw any) (*j.Object, error) {
	const path = "ChatGPT config metadata patch"
	patch, err := shared.AllowedObject(raw, path, configKeys)
	if err != nil {
		return nil, err
	}
	if patch.Field("accounts") == j.Undefined {
		return current, nil
	}
	accounts, _ := patch.Array("accounts")
	if accounts.Len() != 1 {
		return nil, j.TypeErrorf("%s accounts must hold exactly one account", path)
	}
	a, err := shared.AllowedObject(accounts.At(0), path+" account", identityKeys)
	if err != nil {
		return nil, err
	}
	update := j.NewObject()
	for _, k := range []string{"chatgptAccountId", "email", "chatgptUserId", "planType"} {
		v := a.Field(k)
		if v == j.Undefined {
			continue
		}
		if err := shared.AssertStringOrNull(v, path+" "+k); err != nil {
			return nil, err
		}
		if k == "chatgptAccountId" && v != shared.Account(current).Field(k) {
			return nil, j.TypeErrorf("ChatGPT account ID can only be changed by re-importing credentials")
		}
		update.Set(k, v)
	}
	return shared.ReplaceAccount(current, 0, update), nil
}

func text(o *j.Object, key string) string      { v, _ := o.String(key); return v }
func object(o *j.Object, key string) *j.Object { v, _ := o.Object(key); return v }

func first(values ...any) any {
	for _, v := range values {
		if v != nil && v != j.Undefined {
			return v
		}
	}
	return nil
}
