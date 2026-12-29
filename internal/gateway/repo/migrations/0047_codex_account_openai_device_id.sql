-- A random UUIDv4 per account.
UPDATE upstreams
SET state_json = json_set(
  state_json,
  '$.accounts[0].openaiDeviceId',
  lower(
    hex(randomblob(4)) || '-' || hex(randomblob(2)) ||
    '-4' || substr(hex(randomblob(2)), 2) ||
    '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) ||
    '-' || hex(randomblob(6))
  )
)
WHERE provider = 'codex'
  AND state_json IS NOT NULL
  AND json_extract(state_json, '$.accounts[0].openaiDeviceId') IS NULL;
