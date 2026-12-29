package repo

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// Group is a set of users.
type Group struct {
	ID        int64
	Name      string
	Hue       int64 // from 0 to 359
	CreatedAt string
	DeletedAt *string
}

// GroupWithMembers is a group and the ids of its members.
type GroupWithMembers struct {
	Group
	MemberIDs []int64
}

const groupColumns = "id, name, hue, created_at, deleted_at"

func readGroup(scan scanFunc) (*Group, error) {
	var group Group
	err := scan(&group.ID, &group.Name, &group.Hue, &group.CreatedAt, &group.DeletedAt)
	return &group, err
}

// GroupNameKey returns the same text for names that the database considers
// equal: SQLite compares only what precedes a NUL regardless of ASCII case, and
// then the lengths.
func GroupNameKey(name string) string {
	prefix, _, _ := strings.Cut(name, "\x00")
	folded := []byte(prefix)
	for i, b := range folded {
		if b >= 'A' && b <= 'Z' {
			folded[i] = b + 'a' - 'A'
		}
	}
	return encodeJSON(jsonx.NewArray(string(folded), jsonx.Int(int64(len(name)))))
}

// userGroupStatements make a user a member of exactly the given groups.
// Memberships that remain keep the time at which they began.
func userGroupStatements(userID int64, groupIDs []int64, now string) []Statement {
	ids := jsonArray(groupIDs)
	return []Statement{
		statement("DELETE FROM group_members WHERE user_id = ? AND group_id NOT IN (SELECT value FROM json_each(?))", userID, ids),
		statement(`INSERT OR IGNORE INTO group_members (group_id, user_id, created_at)
			SELECT value, ?, ? FROM json_each(?)`, userID, now, ids),
	}
}

func saveGroupStatement(group *Group, id float64) Statement {
	return statement("INSERT INTO groups ("+groupColumns+`) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, hue = excluded.hue, deleted_at = excluded.deleted_at`,
		id, group.Name, group.Hue, group.CreatedAt, group.DeletedAt)
}

// groupMemberStatements is userGroupStatements for the members of a group.
func groupMemberStatements(groupID int64, userIDs []int64, now string) []Statement {
	ids := jsonArray(userIDs)
	return []Statement{
		statement("DELETE FROM group_members WHERE group_id = ? AND user_id NOT IN (SELECT value FROM json_each(?))", groupID, ids),
		statement(`INSERT OR IGNORE INTO group_members (group_id, user_id, created_at)
			SELECT ?, value, ? FROM json_each(?)`, groupID, now, ids),
	}
}

// GroupStore stores groups and their members. Lists are in the order of the
// ids.
type GroupStore struct{ *database }

func (s *GroupStore) query(ctx context.Context, condition string, args ...any) ([]*Group, error) {
	return queryAll(ctx, s.database, readGroup, "SELECT "+groupColumns+" FROM groups "+condition, args...)
}

func (s *GroupStore) queryIDs(ctx context.Context, query string, args ...any) ([]int64, error) {
	return queryAll(ctx, s.database, readColumn[int64], query, args...)
}

// List returns the groups that are not deleted.
func (s *GroupStore) List(ctx context.Context) ([]*Group, error) {
	return s.query(ctx, "WHERE deleted_at IS NULL ORDER BY id")
}

// ListIncludingDeleted returns all groups.
func (s *GroupStore) ListIncludingDeleted(ctx context.Context) ([]*Group, error) {
	return s.query(ctx, "ORDER BY id")
}

// GetByID returns a group that is not deleted, or nil.
func (s *GroupStore) GetByID(ctx context.Context, id int64) (*Group, error) {
	return first(s.query(ctx, "WHERE id = ? AND deleted_at IS NULL", id))
}

// FindByName returns a group that is not deleted, or nil. The case of ASCII
// letters is ignored.
func (s *GroupStore) FindByName(ctx context.Context, name string) (*Group, error) {
	return first(s.query(ctx, "WHERE name = ? AND deleted_at IS NULL", name))
}

// Create inserts a group with an id above all others.
func (s *GroupStore) Create(ctx context.Context, name string, hue int64) (*Group, error) {
	group, err := first(queryAll(ctx, s.database, readGroup, `INSERT INTO groups (id, name, hue, created_at)
		SELECT COALESCE(MAX(id), 0) + 1, ?, ?, ? FROM groups RETURNING `+groupColumns, name, hue, s.isoNow()))
	if err == nil && group == nil {
		err = errors.New("groups.create: insert returned no rows")
	}
	return group, err
}

// Save inserts a group or replaces everything but CreatedAt.
func (s *GroupStore) Save(ctx context.Context, group *Group) error {
	_, err := s.batch(ctx, saveGroupStatement(group, float64(group.ID)))
	return err
}

// Restore saves groups with exactly the given members, or none of them. Groups
// may exchange their names.
func (s *GroupStore) Restore(ctx context.Context, groups []GroupWithMembers) error {
	if len(groups) == 0 {
		return nil
	}
	now := s.isoNow()
	ids := jsonx.NewArray()
	statements := make([]Statement, 1)
	for _, group := range groups {
		id := restoreID(group.ID)
		ids.Append(jsonx.Float(id))
		statements = append(statements, saveGroupStatement(&group.Group, id))
		statements = append(statements, groupMemberStatements(group.ID, group.MemberIDs, s.isoNow())...)
	}
	statements[0] = statement("UPDATE groups SET deleted_at = ? WHERE id IN (SELECT value FROM json_each(?))", now, encodeJSON(ids))
	_, err := s.batch(ctx, statements...)
	return err
}

// SoftDelete marks a group as deleted, removes its members and reports whether
// it was not deleted before.
func (s *GroupStore) SoftDelete(ctx context.Context, id int64) (bool, error) {
	if err := s.before(ctx, "groups.softDelete"); err != nil {
		return false, err
	}
	group, err := s.GetByID(ctx, id)
	if err != nil || group == nil {
		return false, err
	}
	_, err = s.batch(ctx,
		statement("DELETE FROM group_members WHERE group_id = ?", id),
		statement("UPDATE groups SET deleted_at = ? WHERE id = ? AND deleted_at IS NULL", s.isoNow(), id))
	return err == nil, err
}

type groupMember struct{ groupID, userID int64 }

func readGroupMember(scan scanFunc) (groupMember, error) {
	var member groupMember
	err := scan(&member.groupID, &member.userID)
	return member, err
}

// ListMemberships returns the user ids of all groups that have members, even
// if deleted, in ascending order.
func (s *GroupStore) ListMemberships(ctx context.Context) (map[int64][]int64, error) {
	members, err := queryAll(ctx, s.database, readGroupMember,
		"SELECT group_id, user_id FROM group_members ORDER BY group_id, user_id")
	if err != nil {
		return nil, err
	}
	memberships := map[int64][]int64{}
	for _, member := range members {
		memberships[member.groupID] = append(memberships[member.groupID], member.userID)
	}
	return memberships, nil
}

// SetMember adds a user to a group, if neither is deleted, or removes it.
func (s *GroupStore) SetMember(ctx context.Context, groupID, userID int64, included bool) error {
	if !included {
		_, err := s.exec(ctx, "DELETE FROM group_members WHERE group_id = ? AND user_id = ?", groupID, userID)
		return err
	}
	_, err := s.exec(ctx, `INSERT OR IGNORE INTO group_members (group_id, user_id, created_at)
		SELECT groups.id, users.id, ? FROM groups, users
		WHERE groups.id = ? AND groups.deleted_at IS NULL AND users.id = ? AND users.deleted_at IS NULL`,
		s.isoNow(), groupID, userID)
	return err
}

// ReplaceUserGroups makes a user a member of exactly the given groups.
func (s *GroupStore) ReplaceUserGroups(ctx context.Context, userID int64, groupIDs []int64) error {
	if err := s.before(ctx, "groups.replaceUserGroups"); err != nil {
		return err
	}
	_, err := s.batch(ctx, userGroupStatements(userID, groupIDs, s.isoNow())...)
	return err
}

// ListMemberIDs returns the ids of the members, which may be deleted.
func (s *GroupStore) ListMemberIDs(ctx context.Context, groupID int64) ([]int64, error) {
	return s.queryIDs(ctx, "SELECT user_id FROM group_members WHERE group_id = ? ORDER BY user_id", groupID)
}

// ListIDsByUserID returns the ids of the groups of a user that are not deleted.
func (s *GroupStore) ListIDsByUserID(ctx context.Context, userID int64) ([]int64, error) {
	return s.queryIDs(ctx, `SELECT group_id FROM group_members JOIN groups ON groups.id = group_id
		WHERE user_id = ? AND deleted_at IS NULL ORDER BY group_id`, userID)
}

// ListIDsByUserIDs is ListIDsByUserID for several users. The result has an
// entry for each.
func (s *GroupStore) ListIDsByUserIDs(ctx context.Context, userIDs []int64) (map[int64][]int64, error) {
	groupIDs := make(map[int64][]int64, len(userIDs))
	if len(userIDs) == 0 {
		return groupIDs, nil
	}
	for _, id := range userIDs {
		groupIDs[id] = []int64{}
	}
	members, err := queryAll(ctx, s.database, readGroupMember,
		`SELECT group_id, user_id FROM group_members JOIN groups ON groups.id = group_id
		WHERE user_id IN (SELECT value FROM json_each(?)) AND deleted_at IS NULL ORDER BY user_id, group_id`, jsonArray(userIDs))
	if err != nil {
		return nil, err
	}
	for _, member := range members {
		groupIDs[member.userID] = append(groupIDs[member.userID], member.groupID)
	}
	return groupIDs, nil
}

// ReplaceMembers gives a group exactly the given members.
func (s *GroupStore) ReplaceMembers(ctx context.Context, groupID int64, userIDs []int64) error {
	if err := s.before(ctx, "groups.replaceMembers"); err != nil {
		return err
	}
	_, err := s.batch(ctx, groupMemberStatements(groupID, userIDs, s.isoNow())...)
	return err
}

// DeleteMembershipsByUserID removes a user from all groups and returns their
// number.
func (s *GroupStore) DeleteMembershipsByUserID(ctx context.Context, userID int64) (int64, error) {
	return s.exec(ctx, "DELETE FROM group_members WHERE user_id = ?", userID)
}

// DeleteAll removes all groups and memberships.
func (s *GroupStore) DeleteAll(ctx context.Context) error {
	_, err := s.batch(ctx, statement("DELETE FROM group_members"), statement("DELETE FROM groups"))
	return err
}

// Import encodes out-of-range positive IDs as negative float bit patterns.
// Bind the original number so SQLite reports errors in statement order.
func restoreID(id int64) float64 {
	if id < 0 {
		return math.Float64frombits(uint64(-id))
	}
	return float64(id)
}
