package transfer

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

var passkeySchema = z.StrictObject(
	z.F("id", nonEmptyString("id")),
	z.F("userId", positiveInteger("userId")),
	z.F("name", z.String().Trim().Min(1, "Passkey name is required").Refine(func(v j.Value) bool { return j.UTF16Len(v.(string)) <= contracts.PasskeyNameMaxLength }, "Passkey name must be at most 64 characters")),
	z.F("publicKey", nonEmptyString("publicKey")),
	z.F("counter", nonNegativeSafeInteger("counter must be a non-negative integer")),
	z.F("deviceType", z.Enum(contracts.PasskeyDeviceTypes...).Message("deviceType must be singleDevice or multiDevice")),
	z.F("backedUp", z.Boolean().Message("backedUp must be a boolean")),
	z.F("transports", z.Array(z.String().Message("transports entries must be strings")).Message("transports must be an array")),
	z.F("aaguid", z.String().Message("aaguid must be a string")),
	z.F("createdAt", nonEmptyString("createdAt")),
	z.F("lastUsedAt", nullableString("lastUsedAt")),
)

func parsePasskeys(ctx context.Context, o *j.Object, users, bound map[int64]bool) ([]*repo.Passkey, error) {
	seen := map[string]bool{}
	return parseCollection(o, "passkeys", false, func(v j.Value) (*repo.Passkey, error) {
		row, err := parseValue(ctx, passkeySchema, v)
		if err != nil {
			return nil, err
		}
		id, _ := row.String("id")
		userID, _ := importID(row.Field("userId"))
		switch {
		case !users[userID]:
			return nil, fmt.Errorf("user %s does not match any user in the payload", idText(userID))
		case bound[userID]:
			return nil, fmt.Errorf("user %s signs in through a provider and cannot have passkeys", idText(userID))
		case seen[id]:
			return nil, fmt.Errorf("duplicate passkey id %s", id)
		}
		seen[id] = true
		raw, _ := row.Array("transports")
		transports := make([]string, raw.Len())
		for i, v := range raw.All() {
			transports[i] = v.(string)
		}
		return &repo.Passkey{
			ID: id, UserID: userID, Name: row.Field("name").(string), PublicKey: row.Field("publicKey").(string),
			Counter: integer(row, "counter"), DeviceType: row.Field("deviceType").(string), BackedUp: row.Field("backedUp").(bool),
			Transports: transports, AAGUID: row.Field("aaguid").(string), CreatedAt: row.Field("createdAt").(string), LastUsedAt: optionalString(row.Field("lastUsedAt")),
		}, nil
	})
}

func (d *Data) validatePasskeyMerge(existing []*repo.Passkey) error {
	owners := make(map[string]int64, len(existing))
	for _, key := range existing {
		owners[key.ID] = key.UserID
	}
	for _, key := range d.Passkeys {
		if owner, ok := owners[key.ID]; ok && owner != key.UserID {
			return fmt.Errorf("passkey %s already belongs to user %s in this deployment", key.ID, idText(owner))
		}
	}
	return nil
}
