package repo

import (
	"context"
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func decodeAliasTargets(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "model_aliases.targets JSON is malformed for id="+id)
}

func decodeAnnouncedMetadata(raw, id string) (jsonx.Value, error) {
	return parseStoredJSON(raw, "model_aliases.announced_metadata_json JSON is malformed for id="+id)
}

func encodeAliasTargets(alias *contracts.ModelAlias) string { return encodeJSON(alias.TargetsValue()) }

func encodeAnnouncedMetadata(metadata jsonx.Value) *string {
	if metadata == nil {
		return nil
	}
	text := encodeJSON(metadata)
	return &text
}

const modelAliasColumns = "id, name, kind, selection, display_name, visible_in_models_list, targets, announced_metadata_json, sort_order, created_at, updated_at"

func readModelAlias(scan scanFunc) (*contracts.ModelAlias, error) {
	var alias contracts.ModelAlias
	var kind, targetsJSON string
	var visible int64
	var metadataJSON *string
	err := scan(&alias.ID, &alias.Name, &kind, (*string)(&alias.Selection), &alias.DisplayName, &visible,
		&targetsJSON, &metadataJSON, &alias.SortOrder, &alias.CreatedAt, &alias.UpdatedAt)
	if err != nil {
		return nil, err
	}
	alias.VisibleInModelsList = visible != 0
	if alias.Kind, err = shared.ParseModelKind(kind, "model_aliases.kind for "+alias.Name); err != nil {
		return nil, err
	}
	targets, err := decodeAliasTargets(targetsJSON, alias.ID)
	if err != nil {
		return nil, err
	}
	alias.SetTargetsValue(targets)
	if metadataJSON != nil {
		metadata, err := decodeAnnouncedMetadata(*metadataJSON, alias.ID)
		if err != nil {
			return nil, err
		}
		alias.AnnouncedMetadata = metadata
	}
	return &alias, nil
}

func modelAliasValues(alias *contracts.ModelAlias) []any {
	return []any{
		alias.ID, alias.Name, string(alias.Kind), string(alias.Selection), alias.DisplayName, alias.VisibleInModelsList,
		encodeAliasTargets(alias), encodeAnnouncedMetadata(alias.AnnouncedMetadata), alias.SortOrder,
		alias.CreatedAt, alias.UpdatedAt,
	}
}

// ModelAliasStore stores model aliases. Writing a name that another alias has
// fails with "UNIQUE constraint failed: model_aliases.name".
type ModelAliasStore struct{ *database }

func (s *ModelAliasStore) query(ctx context.Context, condition string, args ...any) ([]*contracts.ModelAlias, error) {
	return queryAll(ctx, s.database, readModelAlias, "SELECT "+modelAliasColumns+" FROM model_aliases "+condition, args...)
}

// List returns all aliases in the order of SortOrder and CreatedAt.
func (s *ModelAliasStore) List(ctx context.Context) ([]*contracts.ModelAlias, error) {
	if err := s.before(ctx, "modelAliases.list"); err != nil {
		return nil, err
	}
	return s.query(ctx, "ORDER BY sort_order, created_at")
}

// GetByName returns an alias or nil.
func (s *ModelAliasStore) GetByName(ctx context.Context, name string) (*contracts.ModelAlias, error) {
	return first(s.query(ctx, "WHERE name = ?", name))
}

// GetByID returns an alias or nil.
func (s *ModelAliasStore) GetByID(ctx context.Context, id string) (*contracts.ModelAlias, error) {
	return first(s.query(ctx, "WHERE id = ?", id))
}

// Insert adds an alias.
func (s *ModelAliasStore) Insert(ctx context.Context, alias *contracts.ModelAlias) error {
	if err := s.before(ctx, "modelAliases.insert"); err != nil {
		return err
	}
	_, err := s.exec(ctx, "INSERT INTO model_aliases ("+modelAliasColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", modelAliasValues(alias)...)
	return err
}

// Update replaces an alias that exists.
func (s *ModelAliasStore) Update(ctx context.Context, alias *contracts.ModelAlias) error {
	if err := s.before(ctx, "modelAliases.update"); err != nil {
		return err
	}
	hit, err := s.execHit(ctx, "UPDATE model_aliases SET ("+modelAliasColumns+") = (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11) WHERE id = ?1",
		modelAliasValues(alias)...)
	if err == nil && !hit {
		err = fmt.Errorf("alias %s not found", alias.ID)
	}
	return err
}

// Delete reports whether the alias existed.
func (s *ModelAliasStore) Delete(ctx context.Context, id string) (bool, error) {
	return s.execHit(ctx, "DELETE FROM model_aliases WHERE id = ?", id)
}

// DeleteAll removes all aliases.
func (s *ModelAliasStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM model_aliases")
	return err
}
