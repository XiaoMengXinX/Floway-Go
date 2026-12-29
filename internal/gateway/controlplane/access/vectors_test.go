package access_test

import (
	"testing"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/access"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{}
	for _, file := range []string{
		"checkMany", "createAccessRecord", "createGroup", "deleteAccessRecord", "deleteGroup",
		"getPermissionsData", "listAccessRecords", "listGroups", "permissionView", "principalOrder",
		"reorderAccessRecords", "resolveAccess", "resolveUpstreamAccesses", "setGroupMember",
		"updateAccessRecord", "updateGroup", "writeFailures",
	} {
		handlers[file] = runCase
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}

func setIDs(value any) []int64 {
	var ids []int64
	for _, v := range value.(*testvec.Set).Items {
		id, _ := j.ReadSafeInteger(v)
		ids = append(ids, id)
	}
	return ids
}

func idSet(ids []int64) *testvec.Set {
	result := new(testvec.Set)
	for _, id := range ids {
		result.Items = append(result.Items, j.Int(id))
	}
	return result
}

func runCase(c *testvec.Case) {
	if c.Raw.Has("steps") {
		s := cptest.New(c)
		access.Register(s.Mux, access.Deps{Repo: s.Repo})
		s.Run(c)
		return
	}
	symbol := testvec.Field[string](c, "symbol")
	if symbol == "permissionViewVisiblePrincipals" || symbol == "hasPermissionViewTarget" {
		view := &access.PermissionViewContext{UserIDs: []int64{3, 1}, GroupIDs: []int64{2}}
		if len(c.Args()) != 0 {
			obj := testvec.Arg[*j.Object](c, 0)
			view.UserIDs = setIDs(obj.Field("userIds"))
			view.GroupIDs = setIDs(obj.Field("groupIds"))
		}
		if symbol == "hasPermissionViewTarget" {
			c.Check(access.HasPermissionViewTarget(view), nil)
			return
		}
		out := j.NewArray()
		for _, p := range access.PermissionViewVisiblePrincipals(view) {
			out.Append(p.Object())
		}
		c.Check(out, nil)
		return
	}
	ctx, db := c.Context(), cptest.New(c).Repo
	obj := testvec.Arg[*j.Object](c, 0)
	id, _ := j.ReadSafeInteger(obj.Field("id"))
	admin, _ := obj.Bool("isAdmin")
	user := &repo.User{ID: id, IsAdmin: admin}
	switch symbol {
	case "checkMany", "assertCompatible":
		var checks []ac.AccessCheck
		for _, v := range testvec.Arg[*j.Array](c, 1).All() {
			check := v.(*j.Object)
			target, _ := check.Object("target")
			req, _ := check.Object("requirement")
			perm, _ := req.String("permission")
			level, _ := req.String("level")
			checks = append(checks, ac.AccessCheck{Target: ac.ScopeOf(target), Requirement: ac.AccessRequirement{Permission: perm, Level: level}})
		}
		c.Check(access.CheckMany(ctx, db, user, checks))
	case "resolveUpstreamAccesses":
		var ids []string
		for _, v := range testvec.Arg[*j.Array](c, 1).All() {
			ids = append(ids, v.(string))
		}
		values, err := access.ResolveUpstreamAccesses(ctx, db, user, ids)
		out := new(testvec.Map)
		for id, v := range values.All() {
			out.Entries = append(out.Entries, [2]any{id, j.NewObject(j.M("view", v.View), j.M("edit", v.Edit))})
		}
		c.Check(out, err)
	case "resolveUpstreamEditLevel":
		c.Check(access.ResolveUpstreamEditLevel(ctx, db, user, testvec.Arg[string](c, 1)))
	case "loadPermissionViewContext":
		view, err := access.LoadPermissionViewContext(ctx, db, user)
		if err != nil {
			c.Check(nil, err)
			return
		}
		c.Check(j.NewObject(j.M("userIds", idSet(view.UserIDs)), j.M("groupIds", idSet(view.GroupIDs))), nil)
	case "canViewPermissions":
		c.Check(access.CanViewPermissions(ctx, db, user))
	case "canViewUpstreams":
		c.Check(access.CanViewUpstreams(ctx, db, user))
	case "canViewPrincipal":
		p := testvec.Arg[*j.Object](c, 1)
		kind, _ := p.String("kind")
		principalID, _ := j.ReadSafeInteger(p.Field("id"))
		c.Check(access.CanViewPrincipal(ctx, db, user, ac.AccessPrincipal{Kind: ac.PrincipalKind(kind), ID: principalID}))
	default:
		c.Fatalf("unknown symbol %s", symbol)
	}
}

func TestDirectChecksWithoutStorage(t *testing.T) {
	t.Parallel()
	user := &repo.User{ID: 8}
	results, err := access.CheckMany(t.Context(), nil, user, []ac.AccessCheck{{Target: ac.AccessScope{Kind: ac.UserScope, UserID: user.ID}, Requirement: ac.AccessRequirement{Permission: ac.UserViewStats}}})
	if err != nil || len(results) != 1 || !results[0] {
		t.Fatalf("own stats: %v, %v", results, err)
	}
	for _, admin := range []bool{false, true} {
		user.IsAdmin = admin
		status, message, err := access.FullUpstreamActionError(t.Context(), nil, user, "")
		if err != nil || admin && (status != 0 || message != "") || !admin && (status != 403 || message != "Creating upstream credentials requires administrator privileges") {
			t.Fatalf("admin %v: %d %q %v", admin, status, message, err)
		}
	}
}

func TestFullUpstreamActionRequiresExistingUpstream(t *testing.T) {
	db := cptest.New(&testvec.Case{TB: t, Raw: j.NewObject()}).Repo
	for _, tc := range []struct {
		user    int64
		id      string
		allowed bool
	}{
		{1, "missing", false},
		{1, "up_custom", true},
		{2, "up_custom", false},
		{3, "up_stub", true},
	} {
		subject := &repo.User{ID: tc.user, IsAdmin: tc.user == 1}
		status, message, err := access.FullUpstreamActionError(t.Context(), db, subject, tc.id)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus, wantMessage := 404, "Upstream not found"
		if tc.allowed {
			wantStatus, wantMessage = 0, ""
		}
		if status != wantStatus || message != wantMessage {
			t.Errorf("user %d, %s: got %d %q", tc.user, tc.id, status, message)
		}
	}
}
