package catalog

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type ModelListingCatalog struct {
	AddressableSurfaces
	RealModels []InternalModel
}

func (c ModelListingCatalog) AliasInput(narrow bool) AliasInput {
	index := func(entries []AddressableIDEntry) map[string]InternalModel {
		byID := make(map[string]InternalModel, len(entries))
		for _, e := range entries {
			byID[e.ID] = e.Model
		}
		return byID
	}
	return AliasInput{c.RealModels, index(c.GatewayAddressable), index(c.CallerAddressable), c.Aliases, narrow}
}

func ToPublicModel(m InternalModel) (contracts.PublicModel, error) {
	id := modelID(m)
	name, ok := m.String("display_name")
	if !ok {
		name = id
	}
	scope := object(m, scopeKey)
	if scope == nil {
		scope = boundScope()
	}
	out := jsonx.NewObject(
		jsonx.M("id", id),
		jsonx.M("object", "model"),
		jsonx.M("type", "model"),
		jsonx.M("display_name", name),
		jsonx.M("limits", object(m, "limits").ShallowCopy()),
		jsonx.M("kind", m.Field("kind")),
		jsonx.M("endpoints", object(m, "endpoints").ShallowCopy()),
		jsonx.M(scopeKey, scope),
	)
	out.Set("owned_by", m.Field("owned_by"))
	if created, ok := m.Number("created"); ok {
		ms := created.Float64() * 1000
		if math.Abs(ms) > 8.64e15 || math.IsNaN(ms) {
			return nil, jsonx.RangeErrorf("Invalid time value")
		}
		date := time.UnixMilli(int64(ms)).UTC()
		year := fmt.Sprintf("%04d", date.Year())
		if date.Year() < 0 || date.Year() > 9999 {
			year = fmt.Sprintf("%+07d", date.Year())
		}
		out.Set("created", created)
		out.Set("created_at", year+date.Format("-01-02T15:04:05.000Z"))
	}
	for _, key := range []string{"pricing", "generation"} {
		if v := m.Field(key); v != nil {
			out.Set(key, v)
		}
	}
	if a, ok := m.Object("aliasedFrom"); ok {
		targets, _ := a.Array("targets")
		out.Set("aliasedFrom", jsonx.NewObject(jsonx.M("selection", a.Field("selection")), jsonx.M("targets", targets.ShallowCopy())))
	}
	return out, nil
}

func (r Reader) LoadModelListingCatalog(ctx context.Context, subject Subject, ids []string) (ModelListingCatalog, error) {
	surfaces, err := r.LoadAddressableSurfaces(ctx, subject, ids)
	if err != nil {
		return ModelListingCatalog{}, err
	}
	return ModelListingCatalog{surfaces, ListedRealModels(surfaces.CallerAddressable)}, nil
}

func (r Reader) LoadModels(ctx context.Context, subject Subject, ids []string) (*jsonx.Object, error) {
	c, err := r.LoadModelListingCatalog(ctx, subject, ids)
	if err != nil {
		return nil, err
	}
	models := MergeAliasesIntoModels(c.AliasInput(true))
	data := jsonx.NewArray()
	for _, m := range models {
		public, err := ToPublicModel(m)
		if err != nil {
			return nil, err
		}
		data.Append(public)
	}
	var first, last jsonx.Value
	if len(models) > 0 {
		first = modelID(models[0])
		last = modelID(models[len(models)-1])
	}
	return jsonx.NewObject(jsonx.M("object", "list"), jsonx.M("has_more", false), jsonx.M("first_id", first), jsonx.M("last_id", last), jsonx.M("data", data)), nil
}
