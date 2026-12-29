UPDATE upstreams
SET proxy_fallback_list_json = (
  SELECT json_group_array(
    json(CASE json_extract(entry.value, '$.id')
      WHEN 'direct' THEN json_set(entry.value, '$.id', 'direct_fetch')
      ELSE entry.value
    END) ORDER BY entry.id
  )
  FROM json_each(upstreams.proxy_fallback_list_json) AS entry
)
WHERE EXISTS (
  SELECT 1
  FROM json_each(upstreams.proxy_fallback_list_json) AS entry
  WHERE json_extract(entry.value, '$.id') = 'direct'
);
