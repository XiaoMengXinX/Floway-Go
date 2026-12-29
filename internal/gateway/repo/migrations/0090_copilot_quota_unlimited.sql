UPDATE upstreams
SET state_json = json_set(state_json, '$.quotaSnapshot.data.quotas', json((
  SELECT json_group_object(
    name,
    json(CASE
      WHEN json_extract(quota, '$.entitlement') = -1 AND json_extract(quota, '$.unlimited') IS NOT 1
        THEN json_set(quota, '$.unlimited', json('true'))
      ELSE quota
    END) ORDER BY position
  )
  FROM (
    SELECT entry.id AS position, entry.key AS name, entry.value AS quota
    FROM json_each(upstreams.state_json, '$.quotaSnapshot.data.quotas') AS entry
  )
)))
WHERE provider = 'copilot'
  AND json_type(state_json, '$.quotaSnapshot.data.quotas') = 'object'
  AND EXISTS (
    SELECT 1
    FROM json_each(upstreams.state_json, '$.quotaSnapshot.data.quotas') AS entry
    WHERE json_extract(entry.value, '$.entitlement') = -1 AND json_extract(entry.value, '$.unlimited') IS NOT 1
  );
