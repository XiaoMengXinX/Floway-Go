package cpdump

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func matches(meta contracts.DumpMetadata, opts dump.DumpListOptions) bool {
	failure, _ := meta.Object("error")
	status, hasStatus := meta.Number("status")
	if opts.Failures && failure == nil && (!hasStatus || status.Float64() < 400) && meta.Field("clientDisconnected") != true {
		return false
	}
	if opts.Q == "" {
		return true
	}
	id, _ := meta.String("id")
	path, _ := meta.String("path")
	model, _ := meta.String("model")
	upstream, _ := meta.Object("upstream")
	name, _ := upstream.String("name")
	kind, _ := failure.String("kind")
	if kind == "failed" {
		kind, _ = failure.String("reason")
	}
	var code string
	if hasStatus {
		code = status.String()
	}
	text := strings.Join([]string{id, path, model, name, code, kind}, " ")
	lower := cases.Lower(language.Und)
	return strings.Contains(lower.String(text), lower.String(opts.Q))
}

func event(w http.ResponseWriter, name string, data *j.Object) error {
	body, err := j.Encode(data)
	if err != nil {
		return err
	}
	frame := append([]byte("event: "+name+"\ndata: "), body...)
	frame = append(frame, '\n', '\n')
	if _, err = w.Write(frame); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

// A broker may throw before returning the iterator or during consumption.
func brokerFailure(err *error) {
	if cause := recover(); cause != nil {
		if e, ok := cause.(error); ok {
			*err = e
		} else {
			*err = errors.New(zodx.StringOf(cause))
		}
	}
}

func subscribe(ctx context.Context, broker dump.DumpBroker, key string) (seq iter.Seq2[contracts.DumpMetadata, error], err error) {
	defer brokerFailure(&err)
	return broker.Subscribe(ctx, key), nil
}

func appendEvents(w http.ResponseWriter, seq iter.Seq2[contracts.DumpMetadata, error], opts dump.DumpListOptions) (err error) {
	defer brokerFailure(&err)
	for meta, err := range seq {
		if err != nil {
			return err
		}
		if matches(meta, opts) {
			if err = event(w, "appended", meta); err != nil {
				return err
			}
		}
	}
	return nil
}

func (d Deps) stream(w http.ResponseWriter, r *http.Request, q *j.Object) error {
	key, b, err := d.ownedKey(r)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	seq, err := subscribe(ctx, b.DumpBroker, key)
	if err != nil {
		return err
	}
	opts := snapshotOptions(q)
	records, err := b.DumpStore.List(r.Context(), key, opts)
	if err != nil {
		return err
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("Transfer-Encoding", "chunked")
	w.WriteHeader(200)
	if r.Method == http.MethodHead {
		return nil
	}
	if err = event(w, "snapshot", recordsObject(records)); err != nil {
		return err
	}
	if err = appendEvents(w, seq, opts); err != nil {
		return event(w, "error", j.NewObject(j.M("message", err.Error())))
	}
	return nil
}
