package transfer

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	common "github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type identityParser struct {
	ctx                  context.Context
	users, groups, prefs map[int64]bool
	keys, settings       map[string]bool
}

const retentionError = "dumpRetentionSeconds must be null or a positive integer up to 315360000"

var dumpRetentionSchema = z.Number().Message(retentionError).Int(retentionError).Positive(retentionError).Max(315360000, retentionError).Nullish()

var apiKeySchema = z.Object(
	z.F("userId", positiveInteger("userId")), z.F("deletedAt", nullableString("deletedAt")),
	z.F("id", nonEmptyString("id")), z.F("name", nonEmptyString("name")), z.F("key", nonEmptyString("key")),
	z.F("serverSecret", z.Transform(func(v j.Value) (j.Value, error) {
		s, _ := v.(string)
		return repo.ParseServerSecret(s, "serverSecret")
	})),
	z.F("createdAt", nonEmptyString("createdAt")), z.F("lastUsedAt", z.Optional(nonEmptyString("lastUsedAt"))),
	z.F("dumpRetentionSeconds", dumpRetentionSchema),
)

func (p *identityParser) apiKey(v j.Value) (*repo.APIKey, error) {
	raw, err := parseRecord(v, "record must be an object")
	if err != nil {
		return nil, err
	}
	enabled, ok := raw.Bool("enabled")
	if !ok {
		return nil, errors.New("enabled must be a boolean")
	}
	ids, err := common.ParseUpstreamIDsValue(raw.Field("upstreamIds"))
	if err != nil {
		return nil, err
	}
	o, err := parseValue(p.ctx, apiKeySchema, raw)
	if err != nil {
		return nil, err
	}
	userID, _ := importID(o.Field("userId"))
	key := &repo.APIKey{
		ID: o.Field("id").(string), UserID: userID, Name: o.Field("name").(string), Key: o.Field("key").(string),
		ServerSecret: o.Field("serverSecret").(string), CreatedAt: o.Field("createdAt").(string), LastUsedAt: optionalString(o.Field("lastUsedAt")),
		Enabled: enabled, UpstreamIDs: ids, DeletedAt: optionalString(o.Field("deletedAt")),
	}
	if n, ok := j.ReadSafeInteger(o.Field("dumpRetentionSeconds")); ok {
		key.DumpRetentionSeconds = &n
	}
	p.keys[key.ID] = true
	return key, nil
}

func validateID(v j.Value, field, kind string, seen map[int64]bool) (int64, error) {
	o, ok := v.(*j.Object)
	if !ok {
		return 0, errors.New("record must be an object")
	}
	id, ok := importID(o.Field(field))
	if !ok {
		return 0, fmt.Errorf("%s must be a positive integer", field)
	}
	if seen[id] {
		if field == "userId" {
			return 0, fmt.Errorf("duplicate preferences for user %s", idText(id))
		}
		return 0, fmt.Errorf("duplicate %s id %s", kind, idText(id))
	}
	seen[id] = true
	return id, nil
}

const usernameError = "username must match ^[a-zA-Z0-9_.-]{1,64}$"

var userSchema = z.Object(
	z.F("username", z.String().Message(usernameError).Regex(schemas.UsernamePattern, usernameError)),
	z.F("email", schemas.EmailSchema),
	z.F("passwordHash", z.Custom(func(v j.Value) bool {
		s, _ := v.(string)
		return v == nil || strings.HasPrefix(s, common.PasswordHashScheme+"$")
	}, "passwordHash must be null or start with pbkdf2-sha256$")),
	z.F("isAdmin", z.Boolean().Message("isAdmin must be a boolean")),
	z.F("deletedAt", nullableString("deletedAt")), z.F("createdAt", nonEmptyString("createdAt")),
)

func (p *identityParser) user(v j.Value) (*repo.User, error) {
	id, err := validateID(v, "id", "user", p.users)
	if err != nil {
		return nil, err
	}
	o, err := parseValue(p.ctx, userSchema, v)
	if err != nil {
		return nil, err
	}
	return &repo.User{
		ID: id, Username: o.Field("username").(string), Email: optionalString(o.Field("email")), PasswordHash: optionalString(o.Field("passwordHash")),
		IsAdmin: o.Field("isAdmin").(bool), CreatedAt: o.Field("createdAt").(string), DeletedAt: optionalString(o.Field("deletedAt")),
	}, nil
}

var preferencesSchema = z.Object(z.F("preferences", z.Unknown()))

func (p *identityParser) preferences(v j.Value) (r repo.UserPreferencesRecord, err error) {
	r.UserID, err = validateID(v, "userId", "user", p.prefs)
	if err != nil {
		return r, err
	}
	if !p.users[r.UserID] {
		return r, fmt.Errorf("user %s does not match any user in the payload", idText(r.UserID))
	}
	o, err := parseValue(p.ctx, preferencesSchema, v)
	if err != nil {
		return r, err
	}
	r.Preferences, err = contracts.ParseUserPreferences(o.Field("preferences"))
	return r, err
}

var groupTransferSchema = z.StrictObject(
	z.F("id", z.Unknown()),
	z.F("name", nonEmptyWithError("name must be a non-empty string").Max(64, "name must be 64 characters or fewer")),
	z.F("hue", z.Number().Int().NonNegative().Max(359)), z.F("createdAt", nonEmptyString("createdAt")), z.F("deletedAt", nullableString("deletedAt")),
	z.F("memberIds", z.Array(positiveInteger("memberIds entries")).Refine(func(v j.Value) bool {
		seen := map[int64]bool{}
		for _, raw := range v.(*j.Array).All() {
			id, _ := importID(raw)
			if seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	}, "memberIds contains duplicates")),
)

func (p *identityParser) group(v j.Value) (r repo.GroupWithMembers, err error) {
	r.ID, err = validateID(v, "id", "group", p.groups)
	if err != nil {
		return r, err
	}
	o, err := parseValue(p.ctx, groupTransferSchema, v)
	if err != nil {
		return r, err
	}
	r.Name = o.Field("name").(string)
	r.Hue = integer(o, "hue")
	r.CreatedAt = o.Field("createdAt").(string)
	r.DeletedAt = optionalString(o.Field("deletedAt"))
	members, _ := o.Array("memberIds")
	r.MemberIDs = make([]int64, members.Len())
	for i, v := range members.All() {
		r.MemberIDs[i], _ = importID(v)
	}
	return r, nil
}

var scopeIDPattern = regexp.MustCompile("^[1-9][0-9]*$")

func (p *identityParser) clientSettings(v j.Value) (r repo.ClientSettingsRecord, err error) {
	schema := z.StrictObject(
		z.F("scope", z.Enum("global", "user", "key").Message("scope must be one of global, user, key")),
		z.F("scopeId", nonEmptyString("scopeId")),
		z.F("settings", z.Transform(func(raw j.Value) (j.Value, error) {
			settings, err := contracts.ParseClientSettingsOverrides(raw)
			r.Settings = settings
			return raw, err
		})),
	)
	o, err := parseValue(p.ctx, schema, v)
	if err != nil {
		return r, err
	}
	r.Scope = contracts.SettingsScope(o.Field("scope").(string))
	r.ScopeID = o.Field("scopeId").(string)
	switch r.Scope {
	case contracts.GlobalScope:
		if r.ScopeID != repo.GlobalScopeID {
			return r, errors.New("global clientSettings scopeId must be 'global'")
		}
	case contracts.UserScope:
		if !scopeIDPattern.MatchString(r.ScopeID) {
			return r, errors.New("user clientSettings scopeId must be a positive integer string")
		}
		if !p.users[common.ParseID(r.ScopeID)] {
			return r, fmt.Errorf("user %s does not match any user in the payload", r.ScopeID)
		}
	case contracts.KeyScope:
		if !p.keys[r.ScopeID] {
			return r, fmt.Errorf("api key %s does not match any api key in the payload", r.ScopeID)
		}
	}
	key := string(r.Scope) + ":" + r.ScopeID
	if p.settings[key] {
		return r, fmt.Errorf("duplicate clientSettings for %s", key)
	}
	p.settings[key] = true
	return r, nil
}
