package host

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type repoStore struct {
	store   any
	methods *jsonx.Object
}

type mapEntries []any

func nullable[T any](v *T) any {
	if v == nil {
		return nil
	}
	return *v
}

func integerList(a *jsonx.Array) []int64 {
	ids := make([]int64, a.Len())
	for i, v := range a.All() {
		ids[i] = int64(integer(v))
	}
	return ids
}

func readPasskey(o *jsonx.Object) *repo.Passkey {
	return &repo.Passkey{
		ID: textField(o, "id"), UserID: int64(integer(o.Field("userId"))), Name: textField(o, "name"), PublicKey: textField(o, "publicKey"),
		Counter: int64(integer(o.Field("counter"))), DeviceType: textField(o, "deviceType"), BackedUp: o.Field("backedUp") == true,
		Transports: stringsOf(array(o, "transports")), AAGUID: textField(o, "aaguid"), CreatedAt: textField(o, "createdAt"), LastUsedAt: optional(o, "lastUsedAt"),
	}
}

func passkeyValue(k *repo.Passkey) *jsonx.Object {
	if k == nil {
		return nil
	}
	return object("id", k.ID, "userId", k.UserID, "name", k.Name, "publicKey", k.PublicKey, "counter", k.Counter,
		"deviceType", k.DeviceType, "backedUp", k.BackedUp, "transports", k.Transports, "aaguid", k.AAGUID,
		"createdAt", k.CreatedAt, "lastUsedAt", nullable(k.LastUsedAt))
}

func passkeyList(keys []*repo.Passkey, err error) (any, error) {
	out := make([]*jsonx.Object, len(keys))
	for i, k := range keys {
		out[i] = passkeyValue(k)
	}
	return out, err
}

func passkeys(s *repo.PasskeyStore) repoStore {
	return repoStore{s, object(
		"listAll", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
			return passkeyList(s.ListAll(ctx))
		}),
		"listByUserId", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return passkeyList(s.ListByUserID(ctx, int64(integer(a[0]))))
		}),
		"countByUserIds", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			ids := integerList(asArray(a[0]))
			counts, err := s.CountByUserIDs(ctx, ids)
			if err != nil {
				return nil, err
			}
			entries := make(mapEntries, 0, len(counts))
			for _, id := range ids {
				if count, ok := counts[id]; ok {
					entries = append(entries, []any{id, count})
					delete(counts, id)
				}
			}
			return entries, nil
		}),
		"getById", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			k, err := s.GetByID(ctx, str(a[0]))
			return passkeyValue(k), err
		}),
		"insert", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, s.Insert(ctx, readPasskey(asObject(a[0])))
		}),
		"rename", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			k, err := s.Rename(ctx, str(a[0]), int64(integer(a[1])), str(a[2]))
			return passkeyValue(k), err
		}),
		"recordUse", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, s.RecordUse(ctx, str(a[0]), int64(integer(a[1])), a[2] == true, str(a[3]))
		}),
		"deleteByIdForUser", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return s.DeleteByIDForUser(ctx, str(a[0]), int64(integer(a[1])))
		}),
		"deleteByUserId", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return s.DeleteByUserID(ctx, int64(integer(a[0])))
		}))}
}

func passkeyChallenges(s *repo.PasskeyChallengeStore) repoStore {
	return repoStore{s, object(
		"create", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			return jsonx.Undefined, s.Create(ctx, &repo.PasskeyChallenge{
				ID: textField(o, "id"), Kind: textField(o, "kind"), UserID: intField(o, "userId"), Challenge: textField(o, "challenge"),
				RPID: textField(o, "rpId"), Origin: textField(o, "origin"), ExpiresAt: textField(o, "expiresAt"), CreatedAt: textField(o, "createdAt"),
			})
		}),
		"take", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			c, err := s.Take(ctx, str(a[0]), str(a[1]), str(a[2]))
			if c == nil {
				return nil, err
			}
			return object("id", c.ID, "kind", c.Kind, "userId", nullable(c.UserID), "challenge", c.Challenge,
				"rpId", c.RPID, "origin", c.Origin, "expiresAt", c.ExpiresAt, "createdAt", c.CreatedAt), nil
		}),
		"deleteByUserId", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return s.DeleteByUserID(ctx, int64(integer(a[0])))
		}),
		"deleteExpired", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return s.DeleteExpired(ctx, str(a[0]))
		}))}
}

func siteSettings(s *repo.SiteSettingsStore) repoStore {
	return repoStore{s, object(
		"get", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
			v, err := s.Get(ctx)
			return object("siteName", nullable(v.SiteName), "publicOrigin", nullable(v.PublicOrigin), "offloadLargeRequestFields", nullable(v.OffloadLargeRequestFields)), err
		}),
		"save", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			return jsonx.Undefined, s.Save(ctx, repo.SiteSettings{SiteName: optional(o, "siteName"), PublicOrigin: optional(o, "publicOrigin"), OffloadLargeRequestFields: boolean(o, "offloadLargeRequestFields")})
		}))}
}

func singleSignOn(s *repo.SingleSignOnStore) repoStore {
	return repoStore{s, object(
		"get", asyncCallback(func(ctx context.Context, _ []any) (any, error) {
			v, err := s.Get(ctx)
			return object("enabled", v.Enabled, "providerName", v.ProviderName, "issuer", v.Issuer, "clientId", v.ClientID, "clientSecret", v.ClientSecret,
				"scopes", v.Scopes, "defaultGroupIds", v.DefaultGroupIDArray(), "sessionTtlHours", v.SessionTTLHours), err
		}),
		"save", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			return jsonx.Undefined, s.Save(ctx, repo.SingleSignOnSettings{
				Enabled: o.Field("enabled") == true, ProviderName: textField(o, "providerName"), Issuer: textField(o, "issuer"), ClientID: textField(o, "clientId"),
				ClientSecret: textField(o, "clientSecret"), Scopes: textField(o, "scopes"), DefaultGroupIDs: integerList(array(o, "defaultGroupIds")), SessionTTLHours: int64(integer(o.Field("sessionTtlHours"))),
			})
		}))}
}

func spilledFiles(s *repo.SpilledFileStore) repoStore {
	return repoStore{s, object(
		"stageInboundPack", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, s.StageInboundPack(ctx, str(a[0]), str(a[1]), str(a[2]), int64(integer(a[3])))
		}),
		"claimStagedInboundPack", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return s.ClaimStagedInboundPack(ctx, str(a[0]), str(a[1]), int64(integer(a[2])))
		}))}
}

func restoreUsers(db *repo.Repo) asyncCallback {
	return func(ctx context.Context, a []any) (any, error) {
		o := asObject(a[0])
		input := repo.UsersRestoreInput{Mode: textField(o, "mode")}
		for _, v := range array(o, "users").All() {
			u := asObject(v)
			input.Users = append(input.Users, &repo.User{
				ID: int64(integer(u.Field("id"))), Username: textField(u, "username"), Email: optional(u, "email"),
				PasswordHash: optional(u, "passwordHash"), IsAdmin: u.Field("isAdmin") == true, CreatedAt: textField(u, "createdAt"), DeletedAt: optional(u, "deletedAt"),
			})
		}
		for _, v := range array(o, "externalIdentities").All() {
			e := asObject(v)
			input.ExternalIdentities = append(input.ExternalIdentities, &repo.ExternalIdentity{
				Issuer: textField(e, "issuer"), Subject: textField(e, "subject"), UserID: int64(integer(e.Field("userId"))),
				ProviderUsername: textField(e, "providerUsername"), IDTokenClaims: obj(e, "idTokenClaims"), CreatedAt: textField(e, "createdAt"),
			})
		}
		for _, v := range array(o, "passkeys").All() {
			input.Passkeys = append(input.Passkeys, readPasskey(asObject(v)))
		}
		return jsonx.Undefined, db.RestoreUsers(ctx, input)
	}
}
