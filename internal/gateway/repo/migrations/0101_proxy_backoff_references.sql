CREATE TABLE proxy_upstream_backoffs_new (
  proxy_id TEXT NOT NULL REFERENCES proxies (id) ON DELETE CASCADE,
  upstream_id TEXT NOT NULL REFERENCES upstreams (id) ON DELETE CASCADE,
  fail_count INTEGER NOT NULL DEFAULT 0,
  expires_at INTEGER NOT NULL,
  last_error TEXT,
  last_error_at INTEGER,
  PRIMARY KEY (proxy_id, upstream_id)
);

INSERT INTO proxy_upstream_backoffs_new
SELECT proxy_id, upstream_id, fail_count, expires_at, last_error, last_error_at
FROM proxy_upstream_backoffs
WHERE proxy_id IN (SELECT id FROM proxies) AND upstream_id IN (SELECT id FROM upstreams);

DROP TABLE proxy_upstream_backoffs;
ALTER TABLE proxy_upstream_backoffs_new RENAME TO proxy_upstream_backoffs;

CREATE INDEX idx_proxy_upstream_backoffs_upstream ON proxy_upstream_backoffs (upstream_id);
