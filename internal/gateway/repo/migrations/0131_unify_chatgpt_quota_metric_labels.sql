-- Consolidate historical ChatGPT window samples into the default codex series.
-- Keep other metrics/providers/labels untouched. Latest timestamp wins within
-- each bucket; an existing canonical sample wins ties.
WITH candidates AS (
  SELECT m.upstream_id, m.metric_name, m.metric_labels AS old_labels,
         json_set(m.metric_labels, '$.limit', 'codex') AS labels,
         m.bucket, m.timestamp, m.value
  FROM upstream_metrics m
  JOIN upstreams u ON u.id = m.upstream_id
  WHERE u.kind = 'chatgpt'
    AND m.metric_name = 'quota.window.used_percent'
    AND json_type(m.metric_labels, '$.limit') = 'text'
    AND json_extract(m.metric_labels, '$.limit') IN ('premium', '')
    AND json_type(m.metric_labels, '$.window_seconds') IN ('integer', 'real')
),
ranked AS (
  SELECT *, row_number() OVER (
    PARTITION BY upstream_id, metric_name, labels, bucket
    ORDER BY timestamp DESC, old_labels DESC
  ) AS rank
  FROM candidates
)
INSERT INTO upstream_metrics (upstream_id, metric_name, metric_labels, bucket, timestamp, value)
SELECT upstream_id, metric_name, labels, bucket, timestamp, value
FROM ranked WHERE rank = 1
ON CONFLICT (upstream_id, metric_name, metric_labels, bucket) DO UPDATE
SET timestamp = excluded.timestamp, value = excluded.value
WHERE excluded.timestamp > upstream_metrics.timestamp;

DELETE FROM upstream_metrics
WHERE upstream_id IN (SELECT id FROM upstreams WHERE kind = 'chatgpt')
  AND metric_name = 'quota.window.used_percent'
  AND json_type(metric_labels, '$.limit') = 'text'
  AND json_extract(metric_labels, '$.limit') IN ('premium', '')
  AND json_type(metric_labels, '$.window_seconds') IN ('integer', 'real');
