package settings

import (
	"net/http"
	"strings"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	core "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func nullable[T any](v *T) j.Value {
	if v == nil {
		return nil
	}
	return *v
}

var aliasFields = [][2]string{
	{"id", "id"}, {"name", "name"}, {"kind", "kind"}, {"selection", "selection"},
	{"display_name", "displayName"}, {"visible_in_models_list", "visibleInModelsList"},
	{"targets", "targets"}, {"announced_metadata", "announcedMetadata"},
	{"sort_order", "sortOrder"}, {"created_at", "createdAt"}, {"updated_at", "updatedAt"},
}

func RecordToWire(record *j.Object) *j.Object {
	wire := j.NewObject()
	for _, pair := range aliasFields {
		wire.Set(pair[0], record.Field(pair[1]))
	}
	return wire
}

func WireToRecord(wire, meta *j.Object) *j.Object {
	record := j.NewObject()
	for _, pair := range aliasFields {
		src, key := wire, pair[0]
		switch pair[1] {
		case "id", "sortOrder", "createdAt", "updatedAt":
			src, key = meta, pair[1]
		}
		record.Set(pair[1], src.Field(key))
	}
	return record
}

func aliasRecord(a *contracts.ModelAlias) *j.Object {
	targets := j.NewArray()
	for _, t := range a.Targets {
		targets.Append(t.Object())
	}
	return j.NewObject(j.M("id", a.ID), j.M("name", a.Name), j.M("kind", string(a.Kind)), j.M("selection", string(a.Selection)),
		j.M("displayName", nullable(a.DisplayName)), j.M("visibleInModelsList", a.VisibleInModelsList), j.M("targets", targets),
		j.M("announcedMetadata", a.AnnouncedMetadata), j.M("sortOrder", j.Float(a.SortOrder)), j.M("createdAt", a.CreatedAt), j.M("updatedAt", a.UpdatedAt))
}

func modelAlias(record *j.Object) *contracts.ModelAlias {
	a := &contracts.ModelAlias{}
	a.ID, _ = record.String("id")
	a.Name, _ = record.String("name")
	a.Kind = core.ModelKind(record.Field("kind").(string))
	a.Selection = contracts.AliasSelection(record.Field("selection").(string))
	if name, ok := record.String("displayName"); ok {
		a.DisplayName = &name
	}
	a.VisibleInModelsList = record.Field("visibleInModelsList") == true
	targets, _ := record.Array("targets")
	for _, v := range targets.All() {
		target := v.(*j.Object)
		a.Targets = append(a.Targets, contracts.AliasTargetFromObject(target))
	}
	a.AnnouncedMetadata, _ = record.Get("announcedMetadata")
	order, _ := record.Number("sortOrder")
	a.SortOrder = order.Float64()
	a.CreatedAt, _ = record.String("createdAt")
	a.UpdatedAt, _ = record.String("updatedAt")
	return a
}

func (d Deps) listAliases(w http.ResponseWriter, r *http.Request) error {
	aliases, err := d.Repo.ModelAliases.List(r.Context())
	if err != nil {
		return err
	}
	out := j.NewArray()
	for _, a := range aliases {
		out.Append(RecordToWire(aliasRecord(a)))
	}
	return gwruntime.WriteJSON(w, r, 200, out)
}

func (d Deps) isoNow() string {
	return time.UnixMilli(d.Now()).UTC().Format("2006-01-02T15:04:05.000Z")
}

func (d Deps) createAlias(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	aliases, err := d.Repo.ModelAliases.List(r.Context())
	if err != nil {
		return err
	}
	now := d.isoNow()
	id := gwruntime.ShortIDFromUUID("alias", d.UUID())
	order, ok := body.Number("sort_order")
	if !ok {
		orders := make([]float64, len(aliases))
		for i, a := range aliases {
			orders[i] = a.SortOrder
		}
		order = j.Float(shared.NextSortOrder(orders))
	}
	record := WireToRecord(body, j.NewObject(j.M("id", id), j.M("sortOrder", order), j.M("createdAt", now), j.M("updatedAt", now)))
	return aliasResponse(w, r, 201, record, d.Repo.ModelAliases.Insert(r.Context(), modelAlias(record)))
}

func (d Deps) updateAlias(w http.ResponseWriter, r *http.Request, body *j.Object) error {
	a, err := d.Repo.ModelAliases.GetByID(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if a == nil {
		return gwruntime.WriteError(w, r, 404, "Alias not found")
	}
	order, ok := body.Number("sort_order")
	if !ok {
		order = j.Float(a.SortOrder)
	}
	record := WireToRecord(body, j.NewObject(j.M("id", a.ID), j.M("sortOrder", order), j.M("createdAt", a.CreatedAt), j.M("updatedAt", d.isoNow())))
	return aliasResponse(w, r, 200, record, d.Repo.ModelAliases.Update(r.Context(), modelAlias(record)))
}

func isAliasNameCollision(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: model_aliases.name")
}

func aliasResponse(w http.ResponseWriter, r *http.Request, status int, record *j.Object, err error) error {
	if isAliasNameCollision(err) {
		return gwruntime.WriteError(w, r, 409, "Alias "+record.Field("name").(string)+" already exists")
	}
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, status, RecordToWire(record))
}

func (d Deps) deleteAlias(w http.ResponseWriter, r *http.Request) error {
	if _, err := d.Repo.ModelAliases.Delete(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
