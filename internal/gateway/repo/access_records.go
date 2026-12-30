package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	accessRecordColumns = "id, principal_type, principal_id, scope_json, sort_order, values_json, created_at, updated_at"
	accessRecordOrder   = " ORDER BY principal_type, principal_id, sort_order, id"
)

func readAccessRecord(scan scanFunc) (*accesscontrol.AccessRecord, error) {
	var record accesscontrol.AccessRecord
	var kind, scopeJSON, valuesJSON string
	err := scan(&record.ID, &kind, &record.Principal.ID, &scopeJSON, &record.SortOrder, &valuesJSON, &record.CreatedAt, &record.UpdatedAt)
	if err != nil {
		return nil, err
	}
	record.Principal.Kind = accesscontrol.PrincipalKind(kind)
	if record.Principal.Kind != accesscontrol.UserPrincipal && record.Principal.Kind != accesscontrol.GroupPrincipal {
		return nil, fmt.Errorf("Unknown access principal type %s", kind)
	}
	scope, err := zodx.ParseJSON(scopeJSON)
	if err != nil {
		return nil, err
	}
	values, err := zodx.ParseJSON(valuesJSON)
	if err != nil {
		return nil, err
	}
	scopeObject, _ := scope.(*jsonx.Object)
	record.Scope = accesscontrol.ScopeOf(scopeObject)
	record.Values, _ = values.(*jsonx.Object)
	if err := accesscontrol.ValidateAccessRecordInput(record.AccessRecordInput); err != nil {
		return nil, err
	}
	return &record, nil
}

// AccessRecordStore stores access records. Lists are in the order of principal
// kind, principal id, SortOrder and id.
type AccessRecordStore struct{ *database }

// assertOrderAvailable checks that input does not contradict the existing
// records of its principal, apart from the one with excludedID.
func assertOrderAvailable(input accesscontrol.AccessRecordInput, existing []*accesscontrol.AccessRecord, excludedID *int64) error {
	others := make([]*accesscontrol.AccessRecord, 0, len(existing))
	for _, record := range existing {
		if excludedID != nil && record.ID == *excludedID {
			continue
		}
		if record.Scope.Key() == input.Scope.Key() {
			return &accesscontrol.AccessRecordConflictError{Message: "Access record already exists for this principal and scope"}
		}
		others = append(others, record)
	}
	if input.Scope.Kind != accesscontrol.UpstreamModelScope {
		return nil
	}
	for _, record := range others {
		if record.SortOrder == input.SortOrder && record.Scope.Depth() == input.Scope.Depth() &&
			record.Scope.OrderGroup() == input.Scope.OrderGroup() {
			return &accesscontrol.AccessRecordConflictError{Message: "Access record sortOrder " +
				jsonx.FormatFloat(input.SortOrder) + " is already used at this scope level"}
		}
	}
	return nil
}

func (s *AccessRecordStore) query(ctx context.Context, query string, args ...any) ([]*accesscontrol.AccessRecord, error) {
	return queryAll(ctx, s.database, readAccessRecord, query, args...)
}

// exclusively runs a check and the write that depends on it.
func (s *AccessRecordStore) exclusively(ctx context.Context, run func(queryer) (*accesscontrol.AccessRecord, error)) (*accesscontrol.AccessRecord, error) {
	if _, custom := s.db.Driver().(pairDriver); custom {
		return run(s.db)
	}
	// Hold SQLite's only connection so no other write can run in between.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, sqldb.AsError(err)
	}
	defer conn.Close()
	return run(conn)
}

// List returns all records.
func (s *AccessRecordStore) List(ctx context.Context) ([]*accesscontrol.AccessRecord, error) {
	return s.query(ctx, "SELECT "+accessRecordColumns+" FROM access_records"+accessRecordOrder)
}

// GetByID returns a record or nil.
func (s *AccessRecordStore) GetByID(ctx context.Context, id int64) (*accesscontrol.AccessRecord, error) {
	return getAccessRecord(ctx, s.db, id)
}

func getAccessRecord(ctx context.Context, q queryer, id int64) (*accesscontrol.AccessRecord, error) {
	return first(queryAllOn(ctx, q, readAccessRecord, "SELECT "+accessRecordColumns+" FROM access_records WHERE id = ?", id))
}

// ListByPrincipal returns the records of one principal.
func (s *AccessRecordStore) ListByPrincipal(ctx context.Context, principal accesscontrol.AccessPrincipal) ([]*accesscontrol.AccessRecord, error) {
	return s.ListByPrincipals(ctx, []accesscontrol.AccessPrincipal{principal})
}

// ListByPrincipals returns the records of several principals, those of a
// repeated principal repeatedly.
func (s *AccessRecordStore) ListByPrincipals(ctx context.Context, principals []accesscontrol.AccessPrincipal) ([]*accesscontrol.AccessRecord, error) {
	return listAccessRecords(ctx, s.db, principals...)
}

func listAccessRecords(ctx context.Context, q queryer, principals ...accesscontrol.AccessPrincipal) ([]*accesscontrol.AccessRecord, error) {
	if len(principals) == 0 {
		return []*accesscontrol.AccessRecord{}, nil
	}
	wanted := jsonx.NewArray()
	for _, principal := range principals {
		wanted.Append(principal.Object())
	}
	// CROSS JOIN keeps SQLite from scanning access_records for each principal.
	return queryAllOn(ctx, q, readAccessRecord, "SELECT "+accessRecordColumns+` FROM (
			SELECT json_extract(value, '$.kind') AS kind, json_extract(value, '$.id') AS wanted_id FROM json_each(?)
		) CROSS JOIN access_records ON principal_type = kind AND principal_id = wanted_id`+accessRecordOrder, encodeJSON(wanted))
}

// Save inserts a record or replaces that of the same principal and scope. The
// error for a SortOrder that is taken is an
// [*accesscontrol.AccessRecordConflictError].
func (s *AccessRecordStore) Save(ctx context.Context, input accesscontrol.AccessRecordInput) (*accesscontrol.AccessRecord, error) {
	if err := accesscontrol.ValidateAccessRecordInput(input); err != nil {
		return nil, err
	}
	return s.exclusively(ctx, func(q queryer) (*accesscontrol.AccessRecord, error) { return s.save(ctx, q, input) })
}

func (s *AccessRecordStore) save(ctx context.Context, q queryer, input accesscontrol.AccessRecordInput) (*accesscontrol.AccessRecord, error) {
	existing, err := listAccessRecords(ctx, q, input.Principal)
	if err != nil {
		return nil, err
	}
	var currentID *int64
	for _, record := range existing {
		if record.Scope.Key() == input.Scope.Key() {
			currentID = &record.ID
		}
	}
	if err := assertOrderAvailable(input, existing, currentID); err != nil {
		return nil, err
	}
	now := s.isoNow()
	record, err := first(queryAllOn(ctx, q, readAccessRecord, `INSERT INTO access_records
			(principal_type, principal_id, scope_json, scope_key, sort_order, values_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (principal_type, principal_id, scope_key) DO UPDATE SET scope_json = excluded.scope_json,
			sort_order = excluded.sort_order, values_json = excluded.values_json, updated_at = excluded.updated_at
		RETURNING `+accessRecordColumns,
		string(input.Principal.Kind), input.Principal.ID, encodeJSON(input.Scope.Object()), input.Scope.Key(),
		input.SortOrder, encodeJSON(input.Values), now, now))
	if err == nil && record == nil {
		err = errors.New("accessRecords.save: write returned no rows")
	}
	return record, err
}

// Replace changes a record and returns it, or nil if there is none. If it
// continues to order models of the same upstream for the same principal, it
// keeps its place, even one given meanwhile.
func (s *AccessRecordStore) Replace(ctx context.Context, id int64, input accesscontrol.AccessRecordInput) (*accesscontrol.AccessRecord, error) {
	if err := accesscontrol.ValidateAccessRecordInput(input); err != nil {
		return nil, err
	}
	return s.exclusively(ctx, func(q queryer) (*accesscontrol.AccessRecord, error) { return s.replace(ctx, q, id, input) })
}

func (s *AccessRecordStore) replace(ctx context.Context, q queryer, id int64, input accesscontrol.AccessRecordInput) (*accesscontrol.AccessRecord, error) {
	current, err := getAccessRecord(ctx, q, id)
	if err != nil || current == nil {
		return nil, err
	}
	if accesscontrol.SameModelOrderBoundary(current.AccessRecordInput, input) {
		input.SortOrder = current.SortOrder
	}
	existing, err := listAccessRecords(ctx, q, input.Principal)
	if err != nil {
		return nil, err
	}
	if err := assertOrderAvailable(input, existing, &id); err != nil {
		return nil, err
	}
	scopeJSON := encodeJSON(input.Scope.Object())
	return first(queryAllOn(ctx, q, readAccessRecord, `UPDATE access_records SET
			principal_type = ?1, principal_id = ?2, scope_json = ?3, scope_key = ?4, values_json = ?5, updated_at = ?6,
			sort_order = CASE WHEN principal_type = ?1 AND principal_id = ?2
				AND json_extract(scope_json, '$.kind') = 'upstreamModel' AND json_extract(?3, '$.kind') = 'upstreamModel'
				AND json_extract(scope_json, '$.upstreamId') = json_extract(?3, '$.upstreamId')
				THEN sort_order ELSE ?7 END
		WHERE id = ?8 RETURNING `+accessRecordColumns,
		string(input.Principal.Kind), input.Principal.ID, scopeJSON, input.Scope.Key(), encodeJSON(input.Values),
		s.isoNow(), input.SortOrder, id))
}

// ReorderModel gives all records for models of an upstream, across principals,
// the order of ids and returns them in no particular order. If their current
// order is not expectedIDs or there are none, it returns nil. ids must contain
// all of them.
func (s *AccessRecordStore) ReorderModel(ctx context.Context, upstreamID string, expectedIDs, ids []int64) ([]*accesscontrol.AccessRecord, error) {
	records, err := s.query(ctx, `WITH scoped AS MATERIALIZED (
			SELECT id, sort_order FROM access_records
			WHERE json_extract(scope_json, '$.kind') = 'upstreamModel' AND json_extract(scope_json, '$.upstreamId') = ?
		)
		UPDATE access_records SET
			sort_order = (SELECT key FROM json_each(?) WHERE value = access_records.id), updated_at = ?
		WHERE id IN (SELECT id FROM scoped)
			AND (SELECT json_group_array(id) FROM (SELECT id FROM scoped ORDER BY sort_order, id)) = ?
		RETURNING `+accessRecordColumns,
		upstreamID, jsonArray(ids), s.isoNow(), jsonArray(expectedIDs))
	if err != nil || len(records) == 0 {
		return nil, err
	}
	return records, nil
}

// Delete reports whether the record existed.
func (s *AccessRecordStore) Delete(ctx context.Context, id int64) (bool, error) {
	return s.execHit(ctx, "DELETE FROM access_records WHERE id = ?", id)
}

// DeleteByPrincipal returns the number of deleted records.
func (s *AccessRecordStore) DeleteByPrincipal(ctx context.Context, principal accesscontrol.AccessPrincipal) (int64, error) {
	return s.exec(ctx, "DELETE FROM access_records WHERE principal_type = ? AND principal_id = ?", string(principal.Kind), principal.ID)
}

// DeleteAll removes all records.
func (s *AccessRecordStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM access_records")
	return err
}
