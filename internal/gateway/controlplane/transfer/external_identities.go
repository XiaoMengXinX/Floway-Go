package transfer

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type identityKey struct{ issuer, subject string }

var externalIdentitySchema = z.Object(
	z.F("issuer", nonEmptyWithError("issuer must be a non-empty string")),
	z.F("subject", nonEmptyWithError("subject must be a non-empty string")),
	z.F("userId", positiveInteger("userId")),
	z.F("providerUsername", z.String().Message("providerUsername must be a string")),
	z.F("idTokenClaims", z.Custom(func(v j.Value) bool { _, ok := v.(*j.Object); return ok }, "idTokenClaims must be a JSON object")),
	z.F("createdAt", nonEmptyString("createdAt")),
)

func parseExternalIdentities(ctx context.Context, o *j.Object, users []*repo.User) ([]*repo.ExternalIdentity, error) {
	byID := make(map[int64]*repo.User, len(users))
	for _, u := range users {
		byID[u.ID] = u
	}
	bound := map[int64]bool{}
	seen := map[identityKey]bool{}
	return parseCollection(o, "externalIdentities", false, func(v j.Value) (*repo.ExternalIdentity, error) {
		row, err := parseValue(ctx, externalIdentitySchema, v)
		if err != nil {
			return nil, err
		}
		id, _ := importID(row.Field("userId"))
		key := identityKey{row.Field("issuer").(string), row.Field("subject").(string)}
		switch {
		case byID[id] == nil:
			return nil, fmt.Errorf("user %s does not match any user in the payload", idText(id))
		case byID[id].PasswordHash != nil:
			return nil, fmt.Errorf("user %s signs in through a provider and cannot have a password", idText(id))
		case bound[id]:
			return nil, fmt.Errorf("duplicate external identity for user %s", idText(id))
		case seen[key]:
			return nil, fmt.Errorf("duplicate external identity %s at %s", key.subject, key.issuer)
		}
		bound[id], seen[key] = true, true
		return &repo.ExternalIdentity{
			Issuer: key.issuer, Subject: key.subject, UserID: id,
			ProviderUsername: row.Field("providerUsername").(string),
			IDTokenClaims:    row.Field("idTokenClaims").(*j.Object),
			CreatedAt:        row.Field("createdAt").(string),
		}, nil
	})
}

func (d *Data) validateExternalIdentityMerge(users []*repo.User, identities []*repo.ExternalIdentity) error {
	existing := make(map[int64]*repo.ExternalIdentity, len(users))
	for _, u := range users {
		existing[u.ID] = nil
	}
	owners := make(map[identityKey]int64, len(identities))
	for _, e := range identities {
		key := identityKey{e.Issuer, e.Subject}
		if _, ok := existing[e.UserID]; ok {
			existing[e.UserID] = e
		}
		owners[key] = e.UserID
	}
	incoming := make(map[int64]identityKey, len(d.ExternalIdentities))
	for _, e := range d.ExternalIdentities {
		incoming[e.UserID] = identityKey{e.Issuer, e.Subject}
	}
	for _, u := range d.Users {
		binding, shared := existing[u.ID]
		if !shared {
			continue
		}
		key, bound := incoming[u.ID]
		if bound != (binding != nil) || bound && key != (identityKey{binding.Issuer, binding.Subject}) {
			return fmt.Errorf("user %s is bound to a different external identity in this deployment", idText(u.ID))
		}
	}
	for _, e := range d.ExternalIdentities {
		if owner, ok := owners[incoming[e.UserID]]; ok && owner != e.UserID {
			return fmt.Errorf("the external identity of user %s already belongs to user %s in this deployment", idText(e.UserID), idText(owner))
		}
	}
	return nil
}
