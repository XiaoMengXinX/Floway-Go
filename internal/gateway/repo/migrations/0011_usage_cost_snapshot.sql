ALTER TABLE usage ADD COLUMN cost_json TEXT;

-- Prices are USD per million tokens. Custom and Azure usage has no known price.
CREATE TABLE __usage_lookup_key AS
WITH
  suffixless AS (
    SELECT rowid AS usage_rowid, CASE
      WHEN model_key NOT LIKE 'claude-%' THEN model_key
      WHEN model_key LIKE '%-1m-internal' THEN substr(model_key, 1, length(model_key) - 12)
      WHEN model_key LIKE '%-xhigh' THEN substr(model_key, 1, length(model_key) - 6)
      WHEN model_key LIKE '%-high' THEN substr(model_key, 1, length(model_key) - 5)
      WHEN model_key LIKE '%-1m' THEN substr(model_key, 1, length(model_key) - 3)
      ELSE model_key
    END AS name
    FROM usage
    WHERE upstream IS NULL OR upstream IN (SELECT id FROM upstreams WHERE provider = 'copilot')
  ),
  undated AS (
    SELECT usage_rowid, CASE
      WHEN name LIKE 'claude-%' AND name GLOB '*-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]'
        THEN substr(name, 1, length(name) - 9)
      ELSE name
    END AS name
    FROM suffixless
  )
SELECT usage_rowid, CASE WHEN name LIKE 'claude-%' THEN replace(name, '.', '-') ELSE name END AS name
FROM undated;

CREATE INDEX idx___usage_lookup_key_rowid ON __usage_lookup_key (usage_rowid);

UPDATE usage
SET cost_json = CASE
  WHEN lookup.name GLOB 'claude-opus-4-[567]'
    THEN '{"input":5,"output":25,"cache_read":0.5,"cache_write":6.25}'
  WHEN lookup.name IN ('claude-sonnet-4', 'claude-sonnet-4-5', 'claude-sonnet-4-6')
    THEN '{"input":3,"output":15,"cache_read":0.3,"cache_write":3.75}'
  WHEN lookup.name = 'claude-haiku-4-5' THEN '{"input":1,"output":5,"cache_read":0.1,"cache_write":1.25}'
  WHEN lookup.name = 'gpt-5.5' THEN '{"input":5,"output":30,"cache_read":0.5}'
  WHEN lookup.name = 'gpt-5.4-mini' THEN '{"input":0.75,"output":4.5,"cache_read":0.075}'
  WHEN lookup.name = 'gpt-5.4-nano' THEN '{"input":0.2,"output":1.25,"cache_read":0.02}'
  WHEN lookup.name = 'gpt-5.4' THEN '{"input":2.5,"output":15,"cache_read":0.25}'
  WHEN lookup.name IN ('gpt-5.2', 'gpt-5.2-codex', 'gpt-5.3', 'gpt-5.3-codex')
    THEN '{"input":1.75,"output":14,"cache_read":0.175}'
  WHEN lookup.name = 'gpt-5.1-codex-mini' THEN '{"input":0.25,"output":2,"cache_read":0.025}'
  WHEN lookup.name LIKE 'gpt-5.1%' THEN '{"input":1.25,"output":10,"cache_read":0.125}'
  WHEN lookup.name = 'gpt-5-mini' THEN '{"input":0.25,"output":2,"cache_read":0.025}'
  WHEN lookup.name = 'gpt-41-copilot' OR lookup.name LIKE 'gpt-4.1%' THEN '{"input":2,"output":8,"cache_read":0.5}'
  WHEN lookup.name IN ('gpt-4o-preview', 'gpt-4-o-preview') THEN '{"input":2.5,"output":10,"cache_read":1.25}'
  WHEN lookup.name LIKE 'gpt-4o-mini%' THEN '{"input":0.15,"output":0.6,"cache_read":0.075}'
  WHEN lookup.name = 'gpt-4o' OR lookup.name GLOB 'gpt-4o-[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'
    THEN '{"input":2.5,"output":10,"cache_read":1.25}'
  WHEN lookup.name IN ('gpt-4', 'gpt-4-0613') THEN '{"input":30,"output":60}'
  WHEN lookup.name = 'gpt-4-0125-preview' THEN '{"input":10,"output":30}'
  WHEN lookup.name = 'gpt-3.5-turbo' THEN '{"input":0.5,"output":1.5}'
  WHEN lookup.name = 'gpt-3.5-turbo-0613' THEN '{"input":1.5,"output":2}'
  WHEN lookup.name = 'gemini-2.5-pro' THEN '{"input":1.25,"output":10,"cache_read":0.125}'
  WHEN lookup.name = 'gemini-3-flash-preview' THEN '{"input":0.5,"output":3,"cache_read":0.05}'
  WHEN lookup.name = 'gemini-3.1-pro-preview' THEN '{"input":2,"output":12,"cache_read":0.2}'
  WHEN lookup.name = 'gemini-3.5-flash' THEN '{"input":1.5,"output":9,"cache_read":0.15}'
  WHEN lookup.name LIKE 'grok-code-fast%' THEN '{"input":0.2,"output":1.5}'
  WHEN lookup.name = 'goldeneye' THEN '{"input":1.25,"output":10,"cache_read":0.125}'
  WHEN lookup.name = 'raptor-mini' THEN '{"input":0.25,"output":2,"cache_read":0.025}'
  WHEN lookup.name = 'minimax-m2.5' THEN '{"input":0.3,"output":1.2}'
  WHEN lookup.name LIKE 'text-embedding-3-small%' THEN '{"input":0.02,"output":0}'
  WHEN lookup.name = 'text-embedding-ada-002' THEN '{"input":0.1,"output":0}'
END
FROM __usage_lookup_key AS lookup
WHERE usage.rowid = lookup.usage_rowid;

DROP TABLE __usage_lookup_key;
