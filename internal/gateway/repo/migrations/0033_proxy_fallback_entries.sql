UPDATE upstreams
SET proxy_fallback_list_json = (
  SELECT json_group_array(json_object('id', entry.value) ORDER BY entry.id)
  FROM json_each(upstreams.proxy_fallback_list_json) AS entry
)
WHERE EXISTS (
  SELECT 1 FROM json_each(upstreams.proxy_fallback_list_json) AS entry WHERE entry.type = 'text'
);
