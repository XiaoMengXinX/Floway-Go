// Package cpdump serves request logs for the authenticated user's API keys.
package cpdump

import (
	"io"
	"net/http"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	z "github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	listLimitDefault = 100
	listLimitMax     = 200
)

var listQuery = z.Object(
	z.F("limit", z.Preprocess(func(v j.Value) j.Value { return j.Float(z.ToNumber(v)) }, z.Number().Int().Positive().Max(listLimitMax)).ExactOptional()),
	z.F("before", z.String().Min(1).ExactOptional()),
	z.F("q", z.String().Trim().Max(200).ExactOptional()),
	z.F("failures", z.Enum("true", "false").ExactOptional()),
)

type Deps struct {
	Repo      *repo.Repo
	Resolvers gwruntime.Resolvers
}

func Register(m *routing.Mux, d Deps) {
	const base = "/api/dump/keys/:keyId"
	m.Auth("GET", base+"/records", routing.Query(listQuery, d.list))
	m.Auth("GET", base+"/records/:recordId", d.read)
	m.Auth("GET", base+"/stream", routing.Query(listQuery, d.stream))
}

func (d Deps) ownedKey(r *http.Request) (string, *gwruntime.Bindings, error) {
	key, err := shared.OwnedKeyForUser(r.Context(), d.Repo, r.PathValue("keyId"))
	if err != nil {
		return "", nil, err
	}
	if key == nil {
		return "", nil, &z.RequestError{Status: 404, Message: "Key not found"}
	}
	if key.DumpRetentionSeconds == nil {
		return "", nil, &z.RequestError{Status: 404, Message: "Request logging is not enabled for this API key."}
	}
	bindings, err := d.Resolvers.GatewayRuntimeBindingsFromContext(r)
	return key.ID, bindings, err
}

func snapshotOptions(q *j.Object) dump.DumpListOptions {
	text, _ := q.String("q")
	return dump.DumpListOptions{Q: text, Failures: q.Field("failures") == "true", Limit: listLimitDefault}
}

func recordsObject(records []contracts.DumpMetadata) *j.Object {
	a := j.NewArray()
	for _, record := range records {
		a.Append(record)
	}
	return j.NewObject(j.M("records", a))
}

func (d Deps) list(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	key, b, err := d.ownedKey(r)
	if err != nil {
		return err
	}
	opts := snapshotOptions(q)
	if n, ok := q.Number("limit"); ok {
		opts.Limit = int(n.Float64())
	}
	opts.Before, _ = q.String("before")
	records, err := b.DumpStore.List(r.Context(), key, opts)
	if err != nil {
		return err
	}
	return gwruntime.WriteJSON(w, r, 200, recordsObject(records))
}

func (d Deps) read(w http.ResponseWriter, r *http.Request) error {
	key, b, err := d.ownedKey(r)
	if err != nil {
		return err
	}
	stream, err := b.DumpStore.OpenWireStream(r.Context(), key, r.PathValue("recordId"))
	if err != nil {
		return err
	}
	if stream == nil {
		return gwruntime.WriteError(w, r, 404, "Record not found")
	}
	defer stream.Close()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	if r.Method != http.MethodHead {
		if _, err = io.Copy(w, stream); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	return nil
}
