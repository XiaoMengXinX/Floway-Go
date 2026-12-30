package host

import (
	"context"
	"math"
	"reflect"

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

func readPasskey(o *jsonx.Object) (*repo.Passkey, error) {
	id, err := jsonx.RequireSafeInteger(o.Field("userId"), "userId")
	if err != nil {
		return nil, err
	}
	return &repo.Passkey{
		ID: textField(o, "id"), UserID: id, Name: textField(o, "name"), PublicKey: textField(o, "publicKey"),
		Counter: int64(integer(o.Field("counter"))), DeviceType: textField(o, "deviceType"), BackedUp: o.Field("backedUp") == true,
		Transports: stringsOf(array(o, "transports")), AAGUID: textField(o, "aaguid"), CreatedAt: textField(o, "createdAt"), LastUsedAt: optional(o, "lastUsedAt"),
	}, nil
}

func passkeys(s *repo.PasskeyStore) repoStore {
	return bindStore(s, "listAll", s.ListAll, "listByUserId", repoMatch(s.ListByUserID, []*repo.Passkey{}),
		"countByUserIds", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			keys := asArray(a[0])
			ids := repoIntegerIDs(keys)
			counts, err := s.CountByUserIDs(ctx, ids)
			if err != nil {
				return nil, err
			}
			if len(ids) == keys.Len() {
				return repoMap(ids, counts), nil
			}
			entries := make(mapEntries, 0, keys.Len())
			for _, key := range keys.All() {
				var count int64
				if id, ok := jsonx.ReadSafeInteger(key); ok {
					count = counts[id]
				}
				entries = append(entries, []any{key, count})
			}
			return entries, nil
		}),
		"getById", s.GetByID,
		"insert", func(ctx context.Context, o *jsonx.Object) error {
			key, err := readPasskey(o)
			if err != nil {
				return err
			}
			return s.Insert(ctx, key)
		},
		"rename", func(ctx context.Context, id string, owner any, name string) (*repo.Passkey, error) {
			userID, ok := jsonx.ReadSafeInteger(owner)
			if !ok {
				return nil, nil
			}
			return s.Rename(ctx, id, userID, name)
		},
		"recordUse", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, s.RecordUse(ctx, str(a[0]), int64(integer(a[1])), a[2] == true, str(a[3]))
		}),
		"deleteByIdForUser", func(ctx context.Context, id string, owner any) (bool, error) {
			userID, ok := jsonx.ReadSafeInteger(owner)
			if !ok {
				return false, nil
			}
			return s.DeleteByIDForUser(ctx, id, userID)
		},
		"deleteByUserId", repoMatch(s.DeleteByUserID, 0))
}

func passkeyChallenges(s *repo.PasskeyChallengeStore) repoStore {
	return repoStore{s, object(
		"create", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			o := asObject(a[0])
			var userID *int64
			if err := readRepoValue(ctx, reflect.ValueOf(&userID).Elem(), o.Field("userId")); err != nil {
				return nil, err
			}
			return jsonx.Undefined, s.Create(ctx, &repo.PasskeyChallenge{
				ID: textField(o, "id"), Kind: textField(o, "kind"), UserID: userID, Challenge: textField(o, "challenge"),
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
		"deleteByUserId", repoMatch(s.DeleteByUserID, 0),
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

func singleSignOnGroupIDs(a *jsonx.Array) ([]int64, error) {
	ids := make([]int64, a.Len())
	for i, v := range a.All() {
		id, err := jsonx.RequireSafeInteger(v, "defaultGroupIds")
		if err != nil {
			n, ok := jsonx.ReadFinite(v)
			if !ok || n < 0 {
				return nil, err
			}
			// DefaultGroupIDArray decodes negative keys as float bits. Save
			// preserves the JSON number and Get checks for positive integers.
			id = -int64(math.Float64bits(n))
		}
		ids[i] = id
	}
	return ids, nil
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
			ids, err := singleSignOnGroupIDs(array(o, "defaultGroupIds"))
			if err != nil {
				return nil, err
			}
			return jsonx.Undefined, s.Save(ctx, repo.SingleSignOnSettings{
				Enabled: o.Field("enabled") == true, ProviderName: textField(o, "providerName"), Issuer: textField(o, "issuer"), ClientID: textField(o, "clientId"),
				ClientSecret: textField(o, "clientSecret"), Scopes: textField(o, "scopes"), DefaultGroupIDs: ids, SessionTTLHours: int64(integer(o.Field("sessionTtlHours"))),
			})
		}))}
}

func spilledFiles(s *repo.SpilledFileStore) repoStore {
	return bindStore(s, "claimCollectible", s.ClaimCollectible, "acknowledge", s.Acknowledge,
		"stageInboundPack", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return jsonx.Undefined, s.StageInboundPack(ctx, str(a[0]), str(a[1]), str(a[2]), int64(integer(a[3])))
		}),
		"claimStagedInboundPack", asyncCallback(func(ctx context.Context, a []any) (any, error) {
			return s.ClaimStagedInboundPack(ctx, str(a[0]), str(a[1]), int64(integer(a[2])))
		}))
}

func readUser(u *jsonx.Object) (*repo.User, error) {
	id, err := jsonx.RequireSafeInteger(u.Field("id"), "id")
	if err != nil {
		return nil, err
	}
	return &repo.User{
		ID: id, Username: textField(u, "username"), Email: optional(u, "email"),
		PasswordHash: optional(u, "passwordHash"), IsAdmin: u.Field("isAdmin") == true, CreatedAt: textField(u, "createdAt"), DeletedAt: optional(u, "deletedAt"),
	}, nil
}

func restoreUsers(db *repo.Repo) asyncCallback {
	return func(ctx context.Context, a []any) (any, error) {
		o := asObject(a[0])
		input := repo.UsersRestoreInput{Mode: textField(o, "mode")}
		for _, v := range array(o, "users").All() {
			u, err := readUser(asObject(v))
			if err != nil {
				return nil, err
			}
			input.Users = append(input.Users, u)
		}
		for _, v := range array(o, "externalIdentities").All() {
			e := asObject(v)
			id, err := jsonx.RequireSafeInteger(e.Field("userId"), "userId")
			if err != nil {
				return nil, err
			}
			input.ExternalIdentities = append(input.ExternalIdentities, &repo.ExternalIdentity{
				Issuer: textField(e, "issuer"), Subject: textField(e, "subject"), UserID: id,
				ProviderUsername: textField(e, "providerUsername"), IDTokenClaims: obj(e, "idTokenClaims"), CreatedAt: textField(e, "createdAt"),
			})
		}
		for _, v := range array(o, "passkeys").All() {
			key, err := readPasskey(asObject(v))
			if err != nil {
				return nil, err
			}
			input.Passkeys = append(input.Passkeys, key)
		}
		return jsonx.Undefined, db.RestoreUsers(ctx, input)
	}
}
