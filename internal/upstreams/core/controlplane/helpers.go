package controlplane

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dial"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func IsRecord(v jsonx.Value) bool {
	return jsonx.IsObject(v) || jsonx.IsRawNumber(v)
}

// CloneValue preserves graph identity and all own properties of the input.
func CloneValue(value jsonx.Value) jsonx.Value {
	seen := make(map[any]any)
	var clone func(any) any
	clone = func(v any) any {
		switch v := v.(type) {
		case *jsonx.Object:
			if copy, ok := seen[v]; ok {
				return copy
			}
			copy := jsonx.NewObject()
			seen[v] = copy
			for k, child := range v.All() {
				copy.Define(k, clone(child))
			}
			return copy
		case *jsonx.Array:
			if copy, ok := seen[v]; ok {
				return copy
			}
			copy := v.ShallowCopy()
			seen[v] = copy
			for i, child := range v.All() {
				copy.Set(i, clone(child))
			}
			return copy
		case []byte:
			if len(v) == 0 {
				return slices.Clone(v)
			}
			key := struct {
				data   *byte
				length int
			}{&v[0], len(v)}
			if copy, ok := seen[key]; ok {
				return copy
			}
			copy := slices.Clone(v)
			seen[key] = copy
			return copy
		case jsonx.Number:
			if v.IsRaw() {
				panic(cloneError{message: "[object Object] could not be cloned."})
			}
			return v
		default:
			if reflect.ValueOf(v).Kind() == reflect.Func {
				panic(cloneError{})
			}
			return v
		}
	}
	return clone(value)
}

type cloneError struct{ message string }

func (cloneError) ErrorName() string { return "DataCloneError" }
func (e cloneError) Error() string {
	if e.message != "" {
		return e.message
	}
	return "Function could not be cloned."
}

func HasSecret(v jsonx.Value) bool {
	s, _ := v.(string)
	return s != ""
}

func StatelessUpstream(u *shared.UpstreamRecord) (jsonx.Value, error) {
	if u.State != nil {
		return nil, fmt.Errorf("Upstream %s (%s) must not carry runtime state", u.ID, u.Kind)
	}
	return nil, nil
}

func UpstreamErrorMessage(v any) (string, error) {
	if err, ok := v.(error); ok {
		return err.Error(), nil
	}
	return common.ToString(v)
}

type FetcherOptions struct {
	// A non-nil list, including an empty one, takes precedence over UpstreamID.
	Override        []shared.ProxyFallbackEntry
	UpstreamID      *string
	RuntimeLocation *string
}

type upstreamStore interface {
	GetByID(context.Context, string) (*repo.StoredUpstream, error)
}

func ResolveFetcher(ctx context.Context, options FetcherOptions) (httpx.Fetcher, error) {
	db, err := repo.Get()
	if err != nil {
		return nil, err
	}
	return resolveFetcher(ctx, options, db.Upstreams, &dial.Stores{Proxies: db.Proxies, Backoffs: db.ProxyBackoffs})
}

func resolveFetcher(ctx context.Context, options FetcherOptions, upstreams upstreamStore, stores *dial.Stores) (httpx.Fetcher, error) {
	if options.Override != nil || options.UpstreamID == nil {
		return dial.NewDetachedFetcher(ctx, options.Override, options.RuntimeLocation, stores)
	}
	id := *options.UpstreamID
	row, err := upstreams.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	var records []*shared.UpstreamSnapshot
	if row != nil {
		records = []*shared.UpstreamSnapshot{shared.ToUpstreamSnapshot(&row.UpstreamRecord, row.Version)}
	}
	get, err := dial.NewPerRequestFetcher(ctx, options.RuntimeLocation, records, stores)
	if err != nil {
		return nil, err
	}
	return get(id)
}
