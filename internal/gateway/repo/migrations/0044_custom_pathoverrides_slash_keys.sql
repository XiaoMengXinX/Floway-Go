-- json_patch drops a null override under both names and merges an object into an existing one.
UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.completions'),
  json_object('pathOverrides', json_object('/completions', json_extract(config_json, '$.pathOverrides.completions')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.completions') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.chat_completions'),
  json_object('pathOverrides', json_object('/chat/completions', json_extract(config_json, '$.pathOverrides.chat_completions')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.chat_completions') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.responses'),
  json_object('pathOverrides', json_object('/responses', json_extract(config_json, '$.pathOverrides.responses')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.responses') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.messages'),
  json_object('pathOverrides', json_object('/messages', json_extract(config_json, '$.pathOverrides.messages')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.messages') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.embeddings'),
  json_object('pathOverrides', json_object('/embeddings', json_extract(config_json, '$.pathOverrides.embeddings')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.embeddings') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.images_generations'),
  json_object('pathOverrides', json_object('/images/generations', json_extract(config_json, '$.pathOverrides.images_generations')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.images_generations') IS NOT NULL;

UPDATE upstreams
SET config_json = json_patch(
  json_remove(config_json, '$.pathOverrides.images_edits'),
  json_object('pathOverrides', json_object('/images/edits', json_extract(config_json, '$.pathOverrides.images_edits')))
)
WHERE provider = 'custom' AND json_type(config_json, '$.pathOverrides.images_edits') IS NOT NULL;
