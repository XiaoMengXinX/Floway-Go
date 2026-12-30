package shared

import (
	"context"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type Capabilities struct {
	CanViewPermissions bool
	CanViewUpstreams   bool
}

func userWire(user *repo.User, preferences *jsonx.Object) *jsonx.Object {
	var email jsonx.Value
	if user.Email != nil {
		email = *user.Email
	}
	return jsonx.NewObject(jsonx.M("id", jsonx.Int(user.ID)), jsonx.M("username", user.Username), jsonx.M("email", email), jsonx.M("isAdmin", user.IsAdmin), jsonx.M("preferences", preferences))
}

func UserToSessionWire(user *repo.User, caps Capabilities, preferences *jsonx.Object, hasExternalIdentity bool) *jsonx.Object {
	obj := userWire(user, preferences)
	obj.Set("hasExternalIdentity", hasExternalIdentity)
	obj.Set("canViewPermissions", caps.CanViewPermissions)
	obj.Set("canViewUpstreams", caps.CanViewUpstreams)
	return obj
}

func UserToAccountWire(user *repo.User, preferences *jsonx.Object) *jsonx.Object {
	obj := userWire(user, preferences)
	obj.Set("createdAt", user.CreatedAt)
	return obj
}

func UserToDirectoryWire(user *repo.User, preferences *jsonx.Object, identity *repo.ExternalIdentity, passkeyCount int64) *jsonx.Object {
	obj := UserToAccountWire(user, preferences)
	var external jsonx.Value
	if identity != nil {
		external = jsonx.NewObject(jsonx.M("providerUsername", identity.ProviderUsername))
	}
	obj.Set("externalIdentity", external)
	obj.Set("passkeyCount", jsonx.Int(passkeyCount))
	return obj
}

func UserToAdminWire(user *repo.User, groups *jsonx.Array, preferences *jsonx.Object) *jsonx.Object {
	obj := UserToAccountWire(user, preferences)
	obj.Set("groupIds", groups)
	return obj
}

func IDArray(ids []int64) *jsonx.Array {
	a := jsonx.NewArray()
	for _, id := range ids {
		a.Append(jsonx.Int(id))
	}
	return a
}

func GroupObject(group *repo.Group) *jsonx.Object {
	var deleted jsonx.Value
	if group.DeletedAt != nil {
		deleted = *group.DeletedAt
	}
	return jsonx.NewObject(jsonx.M("id", jsonx.Int(group.ID)), jsonx.M("name", group.Name), jsonx.M("hue", jsonx.Int(group.Hue)), jsonx.M("createdAt", group.CreatedAt), jsonx.M("deletedAt", deleted))
}

type Preferences map[int64]contracts.UserPreferences

func LoadPreferences(ctx context.Context, db *repo.Repo) (Preferences, error) {
	records, err := db.UserPreferences.ListAll(ctx)
	if err != nil {
		return nil, err
	}
	prefs := make(Preferences, len(records))
	for _, r := range records {
		prefs[r.UserID] = r.Preferences
	}
	return prefs, nil
}

func (p Preferences) For(id int64) *jsonx.Object {
	pref, ok := p[id]
	if !ok {
		pref = contracts.DefaultUserPreferences()
	}
	return pref.Object()
}

// Parallel returns on the first failure. Sibling operations continue independently.
func Parallel(tasks ...func() error) error {
	done := make(chan error, len(tasks))
	for _, task := range tasks {
		go func() { done <- task() }()
	}
	for range tasks {
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}
