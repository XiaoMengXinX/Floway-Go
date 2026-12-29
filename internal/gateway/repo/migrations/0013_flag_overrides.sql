ALTER TABLE upstreams RENAME COLUMN enabled_fixes TO flag_overrides;

UPDATE upstreams
SET flag_overrides = (
  SELECT json_group_object(fix.value, json('true') ORDER BY fix.key)
  FROM json_each(upstreams.flag_overrides) AS fix
  WHERE fix.type = 'text'
)
WHERE CASE WHEN json_valid(flag_overrides) THEN json_type(flag_overrides) = 'array' END;

UPDATE upstreams
SET flag_overrides = '{}'
WHERE CASE WHEN json_valid(flag_overrides) THEN json_type(flag_overrides) <> 'object' ELSE 1 END;
