UPDATE access_records
SET values_json = json_set(
  json_remove(values_json, '$."Upstream.Audit"'),
  '$."Upstream.View"',
  json(CASE json_extract(values_json, '$."Upstream.Audit"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE json_type(values_json, '$."Upstream.Audit"') IS NOT NULL;

UPDATE access_records
SET values_json = json_set(
  json_remove(values_json, '$."User.Audit"'),
  '$."User.ViewStats"',
  json(CASE json_extract(values_json, '$."User.Audit"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE json_type(values_json, '$."User.Audit"') IS NOT NULL;

UPDATE access_records
SET values_json = json_set(
  json_remove(values_json, '$."Permission.Audit"'),
  '$."Permission.View"',
  json(CASE json_extract(values_json, '$."Permission.Audit"') WHEN 1 THEN 'true' ELSE 'false' END)
)
WHERE json_type(values_json, '$."Permission.Audit"') IS NOT NULL;
