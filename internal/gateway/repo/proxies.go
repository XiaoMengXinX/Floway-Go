package repo

import (
	"context"
	"math"
)

// Proxy is an outbound proxy.
type Proxy struct {
	ID                 string
	Name               string
	URL                string // may contain credentials
	CreatedAt          string
	UpdatedAt          string
	DialTimeoutSeconds *float64 // nil for the default
}

// ProxyInput is what a caller determines of a proxy.
type ProxyInput struct {
	ID                 string
	Name               string
	URL                string
	DialTimeoutSeconds *float64
}

// ProxyPatch changes the fields that are set.
type ProxyPatch struct {
	Name               Optional[string]
	URL                Optional[string]
	DialTimeoutSeconds Optional[*float64]
}

const proxyColumns = "id, name, url, created_at, updated_at, dial_timeout_seconds"

func readProxy(scan scanFunc) (*Proxy, error) {
	var proxy Proxy
	err := scan(&proxy.ID, &proxy.Name, &proxy.URL, &proxy.CreatedAt, &proxy.UpdatedAt, &proxy.DialTimeoutSeconds)
	return &proxy, err
}

// ProxyStore stores proxies.
type ProxyStore struct{ *database }

// List returns all proxies, the oldest first.
func (s *ProxyStore) List(ctx context.Context) ([]*Proxy, error) {
	return queryAll(ctx, s.database, readProxy, "SELECT "+proxyColumns+" FROM proxies ORDER BY created_at")
}

// GetByID returns a proxy or nil.
func (s *ProxyStore) GetByID(ctx context.Context, id string) (*Proxy, error) {
	return first(queryAll(ctx, s.database, readProxy, "SELECT "+proxyColumns+" FROM proxies WHERE id = ?", id))
}

// Insert adds a proxy.
func (s *ProxyStore) Insert(ctx context.Context, input ProxyInput) (*Proxy, error) {
	now := s.isoNow()
	proxy := &Proxy{input.ID, input.Name, input.URL, now, now, input.DialTimeoutSeconds}
	_, err := s.exec(ctx, "INSERT INTO proxies ("+proxyColumns+") VALUES (?, ?, ?, ?, ?, ?)",
		proxy.ID, proxy.Name, proxy.URL, proxy.CreatedAt, proxy.UpdatedAt, proxy.DialTimeoutSeconds)
	if err != nil {
		return nil, err
	}
	return proxy, nil
}

// Patch changes a proxy and returns it, or nil if there is none, and whether
// its URL has become another one.
func (s *ProxyStore) Patch(ctx context.Context, id string, patch ProxyPatch) (proxy *Proxy, urlChanged bool, err error) {
	proxy, err = s.GetByID(ctx, id)
	if err != nil || proxy == nil {
		return nil, false, err
	}
	if patch.Name.Set {
		proxy.Name = patch.Name.Value
	}
	if patch.URL.Set {
		urlChanged = patch.URL.Value != proxy.URL
		proxy.URL = patch.URL.Value
	}
	if patch.DialTimeoutSeconds.Set {
		proxy.DialTimeoutSeconds = patch.DialTimeoutSeconds.Value
	}
	proxy.UpdatedAt = s.isoNow()
	_, err = s.exec(ctx, "UPDATE proxies SET name = ?, url = ?, dial_timeout_seconds = ?, updated_at = ? WHERE id = ?",
		proxy.Name, proxy.URL, proxy.DialTimeoutSeconds, proxy.UpdatedAt, id)
	if err != nil {
		return nil, false, err
	}
	return proxy, urlChanged, nil
}

// Delete removes a proxy that no upstream refers to, not even a disabled one,
// and reports whether it did.
func (s *ProxyStore) Delete(ctx context.Context, id string) (bool, error) {
	if err := s.before(ctx, "proxies.delete"); err != nil {
		return false, err
	}
	return s.execHit(ctx, `DELETE FROM proxies WHERE id = ?1 AND NOT EXISTS (
		SELECT 1 FROM upstreams, json_each(upstreams.proxy_fallback_list_json) AS entry
		WHERE json_extract(entry.value, '$.id') = proxies.id)`, id)
}

// DeleteAll removes all proxies, even if upstreams refer to them.
func (s *ProxyStore) DeleteAll(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM proxies")
	return err
}

// Save inserts a proxy or replaces everything but CreatedAt.
func (s *ProxyStore) Save(ctx context.Context, input ProxyInput) error {
	now := s.isoNow()
	_, err := s.exec(ctx, "INSERT INTO proxies ("+proxyColumns+`) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, url = excluded.url,
			dial_timeout_seconds = excluded.dial_timeout_seconds, updated_at = excluded.updated_at`,
		input.ID, input.Name, input.URL, now, now, input.DialTimeoutSeconds)
	return err
}

// FindUpstreamsReferencing returns the ids of the upstreams that refer to a
// proxy.
func (s *ProxyStore) FindUpstreamsReferencing(ctx context.Context, id string) ([]string, error) {
	return queryAll(ctx, s.database, readColumn[string], `SELECT DISTINCT upstreams.id
		FROM upstreams, json_each(upstreams.proxy_fallback_list_json) AS entry
		WHERE json_extract(entry.value, '$.id') = ?`, id)
}

// ProxyBackoff keeps an upstream from being dialed through a proxy for a while.
// Times are Unix seconds.
type ProxyBackoff struct {
	ProxyID     string
	UpstreamID  string
	FailCount   int64
	ExpiresAt   int64
	LastError   *string
	LastErrorAt *int64
}

// ProxyDialBackoffPolicy is the duration of the first backoff, which doubles
// with every further failure up to a maximum.
type ProxyDialBackoffPolicy struct {
	InitialDelaySeconds int64
	MaxDelaySeconds     int64
}

// ProxyDialBackoffMaxShift returns how many doublings reach the maximum. More of
// them could overflow.
func ProxyDialBackoffMaxShift(policy ProxyDialBackoffPolicy) int64 {
	return int64(math.Ceil(math.Log2(float64(policy.MaxDelaySeconds) / float64(policy.InitialDelaySeconds))))
}

const proxyBackoffColumns = "proxy_id, upstream_id, fail_count, expires_at, last_error, last_error_at"

// ProxyBackoffStore stores backoffs. Lists include expired ones and are in no
// particular order.
type ProxyBackoffStore struct{ *database }

// RecordDialFailure starts or prolongs the backoff.
func (s *ProxyBackoffStore) RecordDialFailure(ctx context.Context, proxyID, upstreamID, message string, policy ProxyDialBackoffPolicy) error {
	now := s.now().Unix()
	_, err := s.exec(ctx, "INSERT INTO proxy_upstream_backoffs ("+proxyBackoffColumns+`) VALUES (?1, ?2, 1, ?3 + ?4, ?5, ?3)
		ON CONFLICT (proxy_id, upstream_id) DO UPDATE SET fail_count = fail_count + 1,
			expires_at = ?3 + min(?4 * (1 << min(fail_count, ?6)), ?7),
			last_error = excluded.last_error, last_error_at = excluded.last_error_at`,
		proxyID, upstreamID, now, policy.InitialDelaySeconds, message, ProxyDialBackoffMaxShift(policy), policy.MaxDelaySeconds)
	return err
}

// RecordDialSuccess ends the backoff.
func (s *ProxyBackoffStore) RecordDialSuccess(ctx context.Context, proxyID, upstreamID string) error {
	return s.Reset(ctx, proxyID, upstreamID)
}

func (s *ProxyBackoffStore) query(ctx context.Context, condition string, args ...any) ([]ProxyBackoff, error) {
	return queryAll(ctx, s.database, func(scan scanFunc) (ProxyBackoff, error) {
		var row ProxyBackoff
		err := scan(&row.ProxyID, &row.UpstreamID, &row.FailCount, &row.ExpiresAt, &row.LastError, &row.LastErrorAt)
		return row, err
	}, "SELECT "+proxyBackoffColumns+" FROM proxy_upstream_backoffs "+condition, args...)
}

// ListForUpstream returns the backoffs of all proxies for an upstream.
func (s *ProxyBackoffStore) ListForUpstream(ctx context.Context, upstreamID string) ([]ProxyBackoff, error) {
	return s.query(ctx, "WHERE upstream_id = ?", upstreamID)
}

// ListForProxy returns the backoffs of a proxy for all upstreams.
func (s *ProxyBackoffStore) ListForProxy(ctx context.Context, proxyID string) ([]ProxyBackoff, error) {
	return s.query(ctx, "WHERE proxy_id = ?", proxyID)
}

// ListAll returns all backoffs.
func (s *ProxyBackoffStore) ListAll(ctx context.Context) ([]ProxyBackoff, error) {
	return s.query(ctx, "")
}

// ResetForProxy ends all backoffs of a proxy.
func (s *ProxyBackoffStore) ResetForProxy(ctx context.Context, proxyID string) error {
	if err := s.before(ctx, "proxyBackoffs.resetForProxy"); err != nil {
		return err
	}
	_, err := s.exec(ctx, "DELETE FROM proxy_upstream_backoffs WHERE proxy_id = ?", proxyID)
	return err
}

// Reset ends one backoff.
func (s *ProxyBackoffStore) Reset(ctx context.Context, proxyID, upstreamID string) error {
	_, err := s.exec(ctx, "DELETE FROM proxy_upstream_backoffs WHERE proxy_id = ? AND upstream_id = ?", proxyID, upstreamID)
	return err
}
