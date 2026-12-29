package coretest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

// Hasher is the hasher of the vectors. A checkpoint is the []byte written so far,
// to which a blob contributes its TextHash.
type Hasher struct{}

// NewStream implements openairesponses.Hasher.
func (Hasher) NewStream(initial openairesponses.HashCheckpoint) openairesponses.HashStream {
	content, _ := initial.([]byte)
	return &hashStream{bytes.Clone(content)}
}

// Finalize implements openairesponses.Hasher.
func (Hasher) Finalize(checkpoint openairesponses.HashCheckpoint) string {
	content, _ := checkpoint.([]byte)
	mac := hmac.New(sha256.New, []byte("test-secret"))
	mac.Write(content)
	return "v3:" + hex.EncodeToString(mac.Sum(nil))
}

type hashStream struct{ content []byte }

func (s *hashStream) WriteBytes(data []byte) error {
	s.content = append(s.content, data...)
	return nil
}

func (s *hashStream) WriteBlob(blob jsonx.BlobRef) error { return s.WriteBytes([]byte(blob.TextHash)) }

func (s *hashStream) WriteCheckpoint(checkpoint openairesponses.HashCheckpoint) error {
	content, _ := checkpoint.([]byte)
	return s.WriteBytes(content)
}

func (s *hashStream) Checkpoint() openairesponses.HashCheckpoint { return bytes.Clone(s.content) }
func (s *hashStream) Finalize() string                           { return Hasher{}.Finalize(s.content) }

// sessionStore keeps session records in memory.
type sessionStore struct {
	run     *run
	records map[[2]string]core.ResponsesSessionRecord // by upstream and hash
}

func (s *sessionStore) PrefixHasher() openairesponses.Hasher { return Hasher{} }

func (s *sessionStore) LookupLongestPrefix(_ context.Context, upstreamID string, hashes []string, nowMs float64) (*core.ResponsesSessionRecord, error) {
	for _, hash := range hashes {
		if record, ok := s.records[[2]string{upstreamID, hash}]; ok && record.ExpiresAt > nowMs {
			s.run.trace("session.lookup", upstreamID, hashes, nowMs, record.ResponseID)
			return &record, nil
		}
	}
	s.run.trace("session.lookup", upstreamID, hashes, nowMs, nil)
	return nil, nil
}

func (s *sessionStore) Upsert(_ context.Context, record core.ResponsesSessionRecord) error {
	s.run.trace("session.upsert", record)
	key := [2]string{record.UpstreamID, record.PrefixHash}
	if old, ok := s.records[key]; !ok || record.ExpiresAt >= old.ExpiresAt {
		s.records[key] = record
	}
	return nil
}

func (s *sessionStore) DeleteAncestors(_ context.Context, upstreamID, prefixHash string) (int, error) {
	deleted := 0
	for hash := &prefixHash; hash != nil; {
		key := [2]string{upstreamID, *hash}
		record, ok := s.records[key]
		if !ok {
			break
		}
		delete(s.records, key)
		deleted++
		hash = record.ParentPrefixHash
	}
	s.run.trace("session.deleteAncestors", upstreamID, prefixHash, deleted)
	return deleted, nil
}

// upstreamRepo keeps upstreams in memory.
type upstreamRepo struct{ run *run }

func (r upstreamRepo) GetByID(_ context.Context, id string) (*core.VersionedUpstream, error) {
	r.run.trace("repo.getUpstream", id)
	r.run.mu.Lock()
	defer r.run.mu.Unlock()
	if record, ok := r.run.upstreams[id]; ok {
		record := *record
		return &record, nil
	}
	return nil, nil
}

func (r upstreamRepo) SaveState(_ context.Context, id string, mutate func(jsonx.Value, int64) (jsonx.Value, error)) error {
	r.run.mu.Lock()
	defer r.run.mu.Unlock()
	record, ok := r.run.upstreams[id]
	if !ok {
		return &shared.UpstreamGoneError{UpstreamID: id}
	}
	state, err := mutate(record.State, record.Version)
	if err != nil || state == record.State {
		return err
	}
	record.State = state
	r.run.events = append(r.run.events, event("repo.saveState", id, state))
	return nil
}

func (r upstreamRepo) Record(_ context.Context, upstreamID string, sample shared.MetricSample) error {
	r.run.trace("repo.metric", upstreamID, sample.Name, sample.Labels, sample.Value, sample.Timestamp)
	return nil
}

func (r upstreamRepo) RecordAsync(ctx context.Context, upstreamID string, sample shared.MetricSample, done func(error)) {
	done(r.Record(ctx, upstreamID, sample))
}

func upstreamRecord(raw *jsonx.Object) *core.VersionedUpstream {
	record := &core.VersionedUpstream{}
	record.ID, _ = raw.String("id")
	record.Kind, _ = raw.String("kind")
	record.Name, _ = raw.String("name")
	record.Enabled, _ = raw.Bool("enabled")
	record.UsageRefreshIntervalMinutes, _ = jsonx.ReadFinite(raw.Field("usageRefreshIntervalMinutes"))
	record.SortOrder, _ = jsonx.ReadFinite(raw.Field("sortOrder"))
	record.CreatedAt, _ = raw.String("createdAt")
	record.UpdatedAt, _ = raw.String("updatedAt")
	record.Config = raw.Field("config")
	if record.State = raw.Field("state"); record.State == jsonx.Undefined {
		record.State = nil
	}
	record.OptionOverrides, _ = raw.Object("optionOverrides")
	record.Hue, _ = jsonx.ReadFinite(raw.Field("hue"))
	record.Version, _ = jsonx.ReadSafeInteger(raw.Field("version"))
	record.ProxyFallbackList = proxyFallbackList(raw)
	return record
}

func proxyFallbackList(raw *jsonx.Object) []shared.ProxyFallbackEntry {
	var entries []shared.ProxyFallbackEntry
	list, _ := raw.Array("proxyFallbackList")
	for _, item := range list.All() {
		id, _ := item.(*jsonx.Object).String("id")
		entries = append(entries, shared.ProxyFallbackEntry{ID: id})
	}
	return entries
}

// fileStore serves the files of a scenario.
type fileStore struct {
	run   *run
	files map[string][]byte
}

func (s *fileStore) Get(_ context.Context, key string) ([]byte, error) { return s.files[key], nil }

func (s *fileStore) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	s.run.trace("file.open", key)
	content, ok := s.files[key]
	if !ok {
		return nil, nil
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

// captured is a request that was handed to the capture.
type captured struct {
	run    *run
	entry  *jsonx.Object
	events *jsonx.Array
	done   chan struct{} // the body has been read
}

// capture returns a core.Capture that reads bodies if full is set.
func (r *run) capture(full bool) core.Capture {
	return func(request core.CaptureRequest) core.CaptureRecorder {
		c := &captured{run: r, events: jsonx.NewArray(), done: make(chan struct{})}
		c.entry = object("upstreamId", request.UpstreamID, "url", request.URL, "method", request.Method, "headers", request.Headers)
		r.mu.Lock()
		r.captures = append(r.captures, c)
		r.mu.Unlock()
		if !full || request.Stream == nil {
			if full && request.Bytes != nil {
				c.entry.Set("body", Value(request.Bytes))
			}
			close(c.done)
			return c
		}
		body := request.Stream.Open()
		go func() {
			defer close(c.done)
			data, err := io.ReadAll(body)
			body.Close()
			if err != nil {
				c.entry.Set("bodyError", errorObject(err))
				return
			}
			c.entry.Set("body", Value(data))
		}()
		return c
	}
}

func (c *captured) add(name string, args ...any) {
	c.run.mu.Lock()
	defer c.run.mu.Unlock()
	c.events.Append(event(name, args...))
}

func (c *captured) RecordResponse(head core.ResponseHead) { c.add("response", head) }
func (c *captured) RecordChunk(chunk []byte)              { c.add("chunk", chunk) }
func (c *captured) Finish()                               { c.add("finish") }
func (c *captured) Cancel(reason error)                   { c.add("cancel", reason) }
func (c *captured) Fail(err error)                        { c.add("fail", err) }
