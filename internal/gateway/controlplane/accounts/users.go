package accounts

import (
	"context"
	"net/http"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	externalPasswordError = "This account signs in through single sign-on and cannot have a password."
	emailTaken            = "That email address is already in use."
	usernameTaken         = "That username is already taken (usernames are case-insensitive)."
	invalidUser           = "Invalid user ID"
	missingUser           = "User not found"
)

func (d Deps) unknownGroupsError(ctx context.Context, ids []int64) (string, error) {
	if ids == nil {
		return "", nil
	}
	groups, err := d.Repo.Groups.List(ctx)
	if err != nil {
		return "", err
	}
	known := make(map[int64]bool, len(groups))
	for _, g := range groups {
		known[g.ID] = true
	}
	return shared.UnknownIDsError(ids, known, "group"), nil
}

func (d Deps) listUsers(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	users, err := d.Repo.Users.List(ctx)
	if err != nil {
		return err
	}
	ids := make([]int64, len(users))
	for i, u := range users {
		ids[i] = u.ID
	}
	var groups map[int64][]int64
	var prefs shared.Preferences
	err = shared.Parallel(
		func() error { var err error; groups, err = d.Repo.Groups.ListIDsByUserIDs(ctx, ids); return err },
		func() error { var err error; prefs, err = shared.LoadPreferences(ctx, d.Repo); return err },
	)
	if err != nil {
		return err
	}
	out := j.NewArray()
	for _, u := range users {
		out.Append(shared.UserToAdminWire(u, shared.IDArray(groups[u.ID]), prefs.For(u.ID)))
	}
	return gwruntime.WriteJSON(w, r, 200, out)
}

func (d Deps) getUserDirectory(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var dir *repo.UserDirectory
	var identities []*repo.ExternalIdentity
	var removed []*repo.RemovedExternalUser
	var prefs shared.Preferences
	err := shared.Parallel(
		func() error { var err error; dir, err = d.Repo.ReadUserDirectory(ctx); return err },
		func() error { var err error; identities, err = d.Repo.ExternalIdentities.ListAll(ctx); return err },
		func() error {
			var err error
			removed, err = d.Repo.ExternalIdentities.ListRemovedUsers(ctx)
			return err
		},
		func() error { var err error; prefs, err = shared.LoadPreferences(ctx, d.Repo); return err },
	)
	if err != nil {
		return err
	}
	ids := make([]int64, len(dir.Users))
	for i, user := range dir.Users {
		ids[i] = user.ID
	}
	counts, err := d.Repo.Passkeys.CountByUserIDs(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[int64]*repo.ExternalIdentity, len(identities))
	for _, identity := range identities {
		byID[identity.UserID] = identity
	}
	users, groups, memberships := j.NewArray(), j.NewArray(), j.NewArray()
	for _, u := range dir.Users {
		users.Append(shared.UserToDirectoryWire(u, prefs.For(u.ID), byID[u.ID], counts[u.ID]))
	}
	for _, g := range dir.Groups {
		groups.Append(shared.GroupObject(g))
	}
	for _, m := range dir.Memberships {
		memberships.Append(j.NewObject(j.M("groupId", j.Int(m.GroupID)), j.M("userId", j.Int(m.UserID)), j.M("createdAt", m.CreatedAt)))
	}
	removedUsers := j.NewArray()
	for _, u := range removed {
		var email j.Value
		if u.Email != nil {
			email = *u.Email
		}
		removedUsers.Append(j.NewObject(j.M("id", j.Int(u.ID)), j.M("username", u.Username), j.M("email", email), j.M("providerUsername", u.ProviderUsername), j.M("deletedAt", u.DeletedAt)))
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("users", users), j.M("groups", groups), j.M("memberships", memberships), j.M("removedExternalUsers", removedUsers)))
}

func (d Deps) releaseRemovedUser(w http.ResponseWriter, r *http.Request) error {
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidUser)
	}
	released, err := d.Repo.ExternalIdentities.ReleaseRemoved(r.Context(), id)
	if err != nil {
		return err
	}
	if !released {
		return gwruntime.WriteError(w, r, 404, "No deleted user with a single sign-on account has this ID.")
	}
	return ok(w, r)
}

func userEmail(body *j.Object) *string {
	if email, ok := body.String("email"); ok {
		return &email
	}
	return nil
}

func (d Deps) emailInUse(ctx context.Context, email *string, id int64) (bool, error) {
	if email == nil {
		return false, nil
	}
	owner, err := d.Repo.Users.FindByEmail(ctx, *email)
	return owner != nil && owner.ID != id, err
}

func (d Deps) updateOwnEmail(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	method, err := gwruntime.AuthMethodFromContext(ctx)
	if err != nil {
		return err
	}
	if method == "api-key" {
		return gwruntime.WriteError(w, r, 401, "Updating your email requires a signed-in dashboard session or admin key")
	}
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	email := userEmail(body)
	if taken, err := d.emailInUse(ctx, email, user.ID); err != nil {
		return err
	} else if taken {
		return gwruntime.WriteError(w, r, 400, emailTaken)
	}
	user.Email = email
	if err := d.Repo.Users.Save(ctx, user); err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, body)
}

func (d Deps) createUser(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	groups := shared.IDs(body, "groupIds")
	msg, err := d.unknownGroupsError(ctx, groups)
	if err != nil {
		return err
	}
	if msg != "" {
		return gwruntime.WriteError(w, r, 400, msg)
	}
	name, _ := body.String("username")
	existing, err := d.Repo.Users.FindByUsername(ctx, name)
	if err != nil {
		return err
	}
	if existing != nil {
		return gwruntime.WriteError(w, r, 400, usernameTaken)
	}
	email := userEmail(body)
	if taken, err := d.emailInUse(ctx, email, 0); err != nil {
		return err
	} else if taken {
		return gwruntime.WriteError(w, r, 400, emailTaken)
	}
	password, _ := body.String("password")
	hash, err := shared.HashPassword(password, d.Random)
	if err != nil {
		return err
	}
	admin, _ := body.Bool("isAdmin")
	user, err := d.Repo.Users.CreateNewUser(ctx, repo.User{Username: name, Email: email, PasswordHash: &hash, IsAdmin: admin, CreatedAt: d.isoNow()})
	if err != nil {
		return err
	}
	key := repo.APIKey{ID: d.UUID(), UserID: user.ID, Name: "Default", Key: d.Token(), Enabled: true, CreatedAt: d.isoNow()}
	key.ServerSecret, err = d.serverSecret()
	if err != nil {
		return err
	}
	if err := d.Repo.APIKeys.Save(ctx, &key); err != nil {
		return err
	}
	if groups != nil {
		if err := d.Repo.Groups.ReplaceUserGroups(ctx, user.ID, groups); err != nil {
			return err
		}
	}
	groups, err = d.Repo.Groups.ListIDsByUserID(ctx, user.ID)
	if err != nil {
		return err
	}
	prefs, err := d.Repo.UserPreferences.Get(ctx, user.ID)
	if err != nil {
		return err
	}
	wire := shared.UserToAdminWire(user, shared.IDArray(groups), prefs.Object())
	return gwruntime.WriteJSON(w, r, 201, j.NewObject(j.M("user", wire)))
}

func (d Deps) updateUser(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidUser)
	}
	user, err := d.Repo.Users.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if user == nil {
		return gwruntime.WriteError(w, r, 404, missingUser)
	}
	groups := shared.IDs(body, "groupIds")
	msg, err := d.unknownGroupsError(ctx, groups)
	if err != nil {
		return err
	}
	if msg != "" {
		return gwruntime.WriteError(w, r, 400, msg)
	}
	if admin, set := body.Bool("isAdmin"); set {
		if !admin {
			if id == repo.SeedAdminUserID {
				return gwruntime.WriteError(w, r, 400, "Cannot remove administrator access from the primary administrator.")
			}
			self, err := gwruntime.UserFromContext(ctx)
			if err != nil {
				return err
			}
			if self.ID == id {
				return gwruntime.WriteError(w, r, 400, "You cannot remove your own administrator access.")
			}
		}
		user.IsAdmin = admin
	}
	if name, set := body.String("username"); set && name != user.Username {
		other, err := d.Repo.Users.FindByUsername(ctx, name)
		if err != nil {
			return err
		}
		if other != nil && other.ID != id {
			return gwruntime.WriteError(w, r, 400, usernameTaken)
		}
		user.Username = name
	}
	if body.Has("email") {
		email := userEmail(body)
		if email != nil && (user.Email == nil || *email != *user.Email) {
			if taken, err := d.emailInUse(ctx, email, id); err != nil {
				return err
			} else if taken {
				return gwruntime.WriteError(w, r, 400, emailTaken)
			}
		}
		user.Email = email
	}
	password, reset := body.String("password")
	if reset {
		identity, err := d.Repo.ExternalIdentities.GetByUserID(ctx, user.ID)
		if err != nil {
			return err
		}
		if identity != nil {
			return gwruntime.WriteError(w, r, 400, externalPasswordError)
		}
		hash, err := shared.HashPassword(password, d.Random)
		if err != nil {
			return err
		}
		user.PasswordHash = &hash
	}
	if groups == nil {
		err = d.Repo.Users.Save(ctx, user)
	} else {
		err = d.Repo.Users.SaveWithGroups(ctx, user, groups)
	}
	if err != nil {
		return err
	}
	if reset {
		if session := gwruntime.SessionIDFromContext(ctx); session != "" {
			_, err = d.Repo.Sessions.DeleteByUserIDExcept(ctx, id, session)
		} else {
			_, err = d.Repo.Sessions.DeleteByUserID(ctx, id)
		}
		if err != nil {
			return err
		}
	}
	groups, err = d.Repo.Groups.ListIDsByUserID(ctx, id)
	if err != nil {
		return err
	}
	prefs, err := d.Repo.UserPreferences.Get(ctx, id)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, shared.UserToAdminWire(user, shared.IDArray(groups), prefs.Object()))
}

func (d Deps) deleteUser(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := shared.ParseID(r.PathValue("id"))
	if id == 0 {
		return gwruntime.WriteError(w, r, 400, invalidUser)
	}
	if id == repo.SeedAdminUserID {
		return gwruntime.WriteError(w, r, 400, "The default administrator cannot be deleted.")
	}
	self, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	if self.ID == id {
		return gwruntime.WriteError(w, r, 400, "You cannot delete yourself.")
	}
	keys, err := d.Repo.APIKeys.ListByUserID(ctx, id)
	if err != nil {
		return err
	}
	for _, key := range keys {
		d.NotifyDisabled(ctx, key.ID, "deleteUser cascade")
	}
	if _, err := d.Repo.APIKeys.SoftDeleteByUserID(ctx, id); err != nil {
		return err
	}
	if _, err := d.Repo.Sessions.DeleteByUserID(ctx, id); err != nil {
		return err
	}
	if _, err := d.Repo.Passkeys.DeleteByUserID(ctx, id); err != nil {
		return err
	}
	if _, err := d.Repo.PasskeyChallenges.DeleteByUserID(ctx, id); err != nil {
		return err
	}
	if _, err := d.Repo.Groups.DeleteMembershipsByUserID(ctx, id); err != nil {
		return err
	}
	if _, err := d.Repo.AccessRecords.DeleteByPrincipal(ctx, ac.AccessPrincipal{Kind: ac.UserPrincipal, ID: id}); err != nil {
		return err
	}
	deleted, err := d.Repo.Users.SoftDelete(ctx, id)
	if err != nil {
		return err
	}
	if !deleted {
		return gwruntime.WriteError(w, r, 404, missingUser)
	}
	return ok(w, r)
}

func (d Deps) updateOwnPreferences(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	method, err := gwruntime.AuthMethodFromContext(ctx)
	if err != nil {
		return err
	}
	if method == "api-key" {
		return gwruntime.WriteError(w, r, 401, "Preferences require a signed-in dashboard session or admin key")
	}
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	current, err := d.Repo.UserPreferences.Get(ctx, user.ID)
	if err != nil {
		return err
	}
	merged := current.Object()
	merged.Assign(body)
	prefs, err := contracts.ParseUserPreferences(merged)
	if err != nil {
		return err
	}
	if err := d.Repo.UserPreferences.Save(ctx, user.ID, prefs); err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("preferences", merged)))
}

func (d Deps) changeOwnPassword(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	ctx := r.Context()
	session := gwruntime.SessionIDFromContext(ctx)
	if session == "" {
		return gwruntime.WriteError(w, r, 401, "Changing your password requires a signed-in dashboard session")
	}
	user, err := gwruntime.UserFromContext(ctx)
	if err != nil {
		return err
	}
	identity, err := d.Repo.ExternalIdentities.GetByUserID(ctx, user.ID)
	if err != nil {
		return err
	}
	if identity != nil {
		return gwruntime.WriteError(w, r, 400, externalPasswordError)
	}
	if user.PasswordHash == nil {
		return gwruntime.WriteError(w, r, 400, "This account has no password set; ask an admin to reset it.")
	}
	current, _ := body.String("currentPassword")
	matches, err := shared.VerifyPassword(current, *user.PasswordHash)
	if err != nil {
		return err
	}
	if !matches {
		return gwruntime.WriteError(w, r, 400, "Current password is incorrect")
	}
	password, _ := body.String("newPassword")
	hash, err := shared.HashPassword(password, d.Random)
	if err != nil {
		return err
	}
	next := *user
	next.PasswordHash = &hash
	if err := d.Repo.Users.Save(ctx, &next); err != nil {
		return err
	}
	if _, err := d.Repo.Sessions.DeleteByUserIDExcept(ctx, user.ID, session); err != nil {
		return err
	}
	return ok(w, r)
}
