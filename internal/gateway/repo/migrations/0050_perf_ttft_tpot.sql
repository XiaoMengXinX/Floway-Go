DROP TABLE IF EXISTS performance_latency_buckets;
DROP TABLE IF EXISTS performance_buckets;
DROP TABLE IF EXISTS performance_summary;

CREATE TABLE performance_summary (
  hour TEXT NOT NULL,
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT NOT NULL,
  operation TEXT NOT NULL
    CHECK (operation IN ('chat', 'text_completion', 'embeddings', 'image_generation', 'image_edit')),
  runtime_location TEXT NOT NULL DEFAULT 'unknown',
  requests INTEGER NOT NULL DEFAULT 0,
  ttft_samples_ok INTEGER NOT NULL DEFAULT 0,
  errors_with_output INTEGER NOT NULL DEFAULT 0,
  errors_no_output INTEGER NOT NULL DEFAULT 0,
  neutral INTEGER NOT NULL DEFAULT 0,
  tpot_samples INTEGER NOT NULL DEFAULT 0,
  ttft_ms_sum INTEGER NOT NULL DEFAULT 0,
  tpot_us_sum INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (hour, key_id, model, upstream, operation, runtime_location)
);

CREATE TABLE performance_buckets (
  hour TEXT NOT NULL,
  key_id TEXT NOT NULL,
  model TEXT NOT NULL,
  upstream TEXT NOT NULL,
  operation TEXT NOT NULL
    CHECK (operation IN ('chat', 'text_completion', 'embeddings', 'image_generation', 'image_edit')),
  runtime_location TEXT NOT NULL DEFAULT 'unknown',
  metric TEXT NOT NULL CHECK (metric IN ('ttft_ms', 'tpot_us')),
  lower INTEGER NOT NULL,
  upper INTEGER,
  count INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (hour, key_id, model, upstream, operation, runtime_location, metric, lower)
);

CREATE INDEX idx_performance_summary_hour ON performance_summary (hour);
CREATE INDEX idx_performance_buckets_hour ON performance_buckets (hour);
