UPDATE upstreams
SET state_json = json_set(
  state_json,
  '$.accounts[0].quotaSnapshot',
  json_object(
    CASE
      WHEN json_type(state_json, '$.accounts[0].quotaSnapshot.data.active_limit') = 'text'
        AND trim(json_extract(state_json, '$.accounts[0].quotaSnapshot.data.active_limit'))
          NOT IN ('', '__proto__', 'constructor', 'prototype')
        THEN trim(json_extract(state_json, '$.accounts[0].quotaSnapshot.data.active_limit'))
      ELSE 'unknown'
    END,
    json_object(
      'data', json_extract(state_json, '$.accounts[0].quotaSnapshot.data'),
      'fetchedAt', json_extract(state_json, '$.accounts[0].quotaSnapshot.fetchedAt')
    )
  )
)
WHERE provider = 'codex'
  AND json_type(state_json, '$.accounts[0].quotaSnapshot') = 'object'
  AND json_type(state_json, '$.accounts[0].quotaSnapshot.fetchedAt') IN ('integer', 'real')
  AND json_type(state_json, '$.accounts[0].quotaSnapshot.data') = 'object';
