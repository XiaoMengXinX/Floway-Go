-- Each option is decided by one flag, or by the first enabled flag of a group ordered by priority.
-- default_kind names the upstream kind on which a flag is enabled by default, or '*' for all of them.
WITH option_flags (option, priority, flag, enabled_value, disabled_value, grouped, default_kind) AS (
  VALUES
    ('anthropicMessagesStripBillingAttribution', 1, 'strip-billing-attribution', 'true', 'false', 0, NULL),
    ('anthropicMessagesWebSearch', 1, 'anthropic-messages-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('disableReasoningOnForcedToolChoice', 1, 'disable-reasoning-on-forced-tool-choice', 'true', 'false', 0, NULL),
    ('emptyToolsToolChoiceNone', 1, 'empty-tools-tool-choice-none', 'true', 'false', 0, NULL),
    ('inlineSystem', 1, 'rewrite-mid-conv-system-to-user', '"rewrite-all"', '"keep"', 1, NULL),
    ('inlineSystem', 2, 'rewrite-disallowed-mid-conv-system-to-user', '"rewrite-disallowed"', '"keep"', 1, 'claude-code'),
    ('instructionRole', 1, 'rewrite-developer-to-system', '"system"', '"preserve"', 1, NULL),
    ('instructionRole', 2, 'rewrite-system-to-developer', '"developer"', '"preserve"', 1, 'chatgpt'),
    ('openaiChatCompletionsCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesAgentMessages', 1, 'openai-responses-agent-message-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCollaboration', 1, 'openai-responses-collaboration-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCompaction', 1, 'openai-responses-compact-shim', '"shim"', '"native"', 1, '*'),
    ('openaiResponsesCompaction', 2, 'openai-responses-compact-decrypt', '"native-decrypt"', '"native"', 1, NULL),
    ('openaiResponsesCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesImageGeneration', 1, 'openai-responses-image-generation-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesNullUnresolvedFunctionCallNamespace', 1, 'openai-responses-null-unresolved-function-call-namespace', 'true', 'false', 0, NULL),
    ('openaiResponsesStandaloneToolOutput', 1, 'openai-responses-standalone-tool-output-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesStore', 1, 'openai-responses-store-false', '"force-false"', '"preserve"', 0, NULL),
    ('openaiResponsesWebSearch', 1, 'openai-responses-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('streamItemSerialization', 1, 'serialize-stream-items', '"always"', '"auto"', 0, NULL),
    ('stripPromptCacheKey', 1, 'strip-prompt-cache-key', 'true', 'false', 0, NULL),
    ('usageCachedTokensAccounting', 1, 'usage-exclusive-cached-tokens', '"exclusive"', '"auto"', 0, NULL),
    ('vendorDialect', 1, 'vendor-deepseek', '"deepseek"', '"standard"', 1, NULL),
    ('vendorDialect', 2, 'vendor-qwen', '"qwen"', '"standard"', 1, NULL),
    ('vendorDialect', 3, 'vendor-mistral', '"mistral"', '"standard"', 1, NULL)
),
override_sources AS MATERIALIZED (
  SELECT model.rowid AS id, model.config_json -> '$.flagOverrides' AS overrides,
    upstreams.flag_overrides AS upstream_overrides, upstreams.kind AS upstream_kind
  FROM upstream_manual_models AS model
  LEFT JOIN upstreams ON upstreams.id = model.upstream_id
  WHERE CASE WHEN json_valid(model.config_json) THEN json_type(model.config_json, '$.flagOverrides') = 'object' END
),
converted_overrides AS (
  SELECT source.id, json_group_object(converted.option, json(converted.value) ORDER BY converted.option) AS options
  FROM override_sources AS source
  JOIN (
    SELECT
      source.id AS source_id,
      option,
      CASE json_extract(source.overrides, '$."' || flag || '"') WHEN 1 THEN enabled_value ELSE disabled_value END
        AS value
    FROM override_sources AS source, option_flags
    WHERE NOT grouped AND json_extract(source.overrides, '$."' || flag || '"') IN (0, 1)
    UNION ALL
    SELECT
      source.id,
      option_group.option,
      COALESCE(
        (
          SELECT enabled_value
          FROM option_flags
          WHERE option = option_group.option
            AND COALESCE(
              json_extract(source.overrides, '$."' || flag || '"'),
              CASE
              WHEN json_valid(source.upstream_overrides) THEN json_extract(source.upstream_overrides, '$."' || flag || '"')
              WHEN NOT EXISTS (
                SELECT 1 FROM option_flags AS earlier
                WHERE earlier.option = option_group.option
                  AND earlier.priority < option_flags.priority
                  AND json_type(source.overrides, '$."' || earlier.flag || '"') IS NOT NULL
                  AND json_extract(source.overrides, '$."' || earlier.flag || '"') = 1
              ) THEN json_extract(source.upstream_overrides, '$."' || flag || '"')
              ELSE 0
            END,
              default_kind IN ('*', source.upstream_kind)
            ) = 1
          ORDER BY priority
          LIMIT 1
        ),
        option_group.disabled_value
      )
    FROM override_sources AS source, option_flags AS option_group
    WHERE option_group.grouped AND option_group.priority = 1 AND EXISTS (
      SELECT 1
      FROM option_flags
      WHERE option = option_group.option AND json_type(source.overrides, '$."' || flag || '"') IS NOT NULL
    )
  ) AS converted ON converted.source_id = source.id
  WHERE source.upstream_kind IS NOT NULL
  GROUP BY source.id
)
UPDATE upstream_manual_models
SET config_json = CASE
  WHEN converted.options IS NULL THEN json_remove(config_json, '$.flagOverrides')
  ELSE json_set(json_remove(config_json, '$.flagOverrides'), '$.optionOverrides', json(converted.options))
END
FROM override_sources AS source
LEFT JOIN converted_overrides AS converted USING (id)
WHERE source.id = upstream_manual_models.rowid;

WITH option_flags (option, priority, flag, enabled_value, disabled_value, grouped, default_kind) AS (
  VALUES
    ('anthropicMessagesStripBillingAttribution', 1, 'strip-billing-attribution', 'true', 'false', 0, NULL),
    ('anthropicMessagesWebSearch', 1, 'anthropic-messages-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('disableReasoningOnForcedToolChoice', 1, 'disable-reasoning-on-forced-tool-choice', 'true', 'false', 0, NULL),
    ('emptyToolsToolChoiceNone', 1, 'empty-tools-tool-choice-none', 'true', 'false', 0, NULL),
    ('inlineSystem', 1, 'rewrite-mid-conv-system-to-user', '"rewrite-all"', '"keep"', 1, NULL),
    ('inlineSystem', 2, 'rewrite-disallowed-mid-conv-system-to-user', '"rewrite-disallowed"', '"keep"', 1, 'claude-code'),
    ('instructionRole', 1, 'rewrite-developer-to-system', '"system"', '"preserve"', 1, NULL),
    ('instructionRole', 2, 'rewrite-system-to-developer', '"developer"', '"preserve"', 1, 'chatgpt'),
    ('openaiChatCompletionsCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesAgentMessages', 1, 'openai-responses-agent-message-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCollaboration', 1, 'openai-responses-collaboration-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCompaction', 1, 'openai-responses-compact-shim', '"shim"', '"native"', 1, '*'),
    ('openaiResponsesCompaction', 2, 'openai-responses-compact-decrypt', '"native-decrypt"', '"native"', 1, NULL),
    ('openaiResponsesCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesImageGeneration', 1, 'openai-responses-image-generation-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesNullUnresolvedFunctionCallNamespace', 1, 'openai-responses-null-unresolved-function-call-namespace', 'true', 'false', 0, NULL),
    ('openaiResponsesStandaloneToolOutput', 1, 'openai-responses-standalone-tool-output-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesStore', 1, 'openai-responses-store-false', '"force-false"', '"preserve"', 0, NULL),
    ('openaiResponsesWebSearch', 1, 'openai-responses-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('streamItemSerialization', 1, 'serialize-stream-items', '"always"', '"auto"', 0, NULL),
    ('stripPromptCacheKey', 1, 'strip-prompt-cache-key', 'true', 'false', 0, NULL),
    ('usageCachedTokensAccounting', 1, 'usage-exclusive-cached-tokens', '"exclusive"', '"auto"', 0, NULL),
    ('vendorDialect', 1, 'vendor-deepseek', '"deepseek"', '"standard"', 1, NULL),
    ('vendorDialect', 2, 'vendor-qwen', '"qwen"', '"standard"', 1, NULL),
    ('vendorDialect', 3, 'vendor-mistral', '"mistral"', '"standard"', 1, NULL)
)
UPDATE upstream_models
SET model_json = json_set(json_remove(model_json, '$.enabledFlags'), '$.options', json((
  SELECT json_group_object(option_group.option, json(COALESCE(
    (
      SELECT enabled_value
      FROM option_flags
      WHERE option = option_group.option AND flag IN (
        SELECT value FROM json_each(upstream_models.model_json, '$.enabledFlags')
      )
      ORDER BY priority
      LIMIT 1
    ),
    option_group.disabled_value
  )) ORDER BY option_group.option)
  FROM option_flags AS option_group
  WHERE option_group.priority = 1
)))
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json, '$.enabledFlags') = 'array' END;

WITH option_flags (option, priority, flag, enabled_value, disabled_value, grouped, default_kind) AS (
  VALUES
    ('anthropicMessagesStripBillingAttribution', 1, 'strip-billing-attribution', 'true', 'false', 0, NULL),
    ('anthropicMessagesWebSearch', 1, 'anthropic-messages-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('disableReasoningOnForcedToolChoice', 1, 'disable-reasoning-on-forced-tool-choice', 'true', 'false', 0, NULL),
    ('emptyToolsToolChoiceNone', 1, 'empty-tools-tool-choice-none', 'true', 'false', 0, NULL),
    ('inlineSystem', 1, 'rewrite-mid-conv-system-to-user', '"rewrite-all"', '"keep"', 1, NULL),
    ('inlineSystem', 2, 'rewrite-disallowed-mid-conv-system-to-user', '"rewrite-disallowed"', '"keep"', 1, 'claude-code'),
    ('instructionRole', 1, 'rewrite-developer-to-system', '"system"', '"preserve"', 1, NULL),
    ('instructionRole', 2, 'rewrite-system-to-developer', '"developer"', '"preserve"', 1, 'chatgpt'),
    ('openaiChatCompletionsCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesAgentMessages', 1, 'openai-responses-agent-message-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCollaboration', 1, 'openai-responses-collaboration-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCompaction', 1, 'openai-responses-compact-shim', '"shim"', '"native"', 1, '*'),
    ('openaiResponsesCompaction', 2, 'openai-responses-compact-decrypt', '"native-decrypt"', '"native"', 1, NULL),
    ('openaiResponsesCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesImageGeneration', 1, 'openai-responses-image-generation-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesNullUnresolvedFunctionCallNamespace', 1, 'openai-responses-null-unresolved-function-call-namespace', 'true', 'false', 0, NULL),
    ('openaiResponsesStandaloneToolOutput', 1, 'openai-responses-standalone-tool-output-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesStore', 1, 'openai-responses-store-false', '"force-false"', '"preserve"', 0, NULL),
    ('openaiResponsesWebSearch', 1, 'openai-responses-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('streamItemSerialization', 1, 'serialize-stream-items', '"always"', '"auto"', 0, NULL),
    ('stripPromptCacheKey', 1, 'strip-prompt-cache-key', 'true', 'false', 0, NULL),
    ('usageCachedTokensAccounting', 1, 'usage-exclusive-cached-tokens', '"exclusive"', '"auto"', 0, NULL),
    ('vendorDialect', 1, 'vendor-deepseek', '"deepseek"', '"standard"', 1, NULL),
    ('vendorDialect', 2, 'vendor-qwen', '"qwen"', '"standard"', 1, NULL),
    ('vendorDialect', 3, 'vendor-mistral', '"mistral"', '"standard"', 1, NULL)
),
override_sources AS MATERIALIZED (
  SELECT model.rowid AS id, model.model_json -> '$.flagOverrides' AS overrides,
    upstreams.flag_overrides AS upstream_overrides, upstreams.kind AS upstream_kind
  FROM upstream_models AS model
  LEFT JOIN upstreams ON upstreams.id = model.upstream_id
  WHERE CASE WHEN json_valid(model.model_json) THEN json_type(model.model_json, '$.flagOverrides') = 'object' END
),
converted_overrides AS (
  SELECT source.id, json_group_object(converted.option, json(converted.value) ORDER BY converted.option) AS options
  FROM override_sources AS source
  JOIN (
    SELECT
      source.id AS source_id,
      option,
      CASE json_extract(source.overrides, '$."' || flag || '"') WHEN 1 THEN enabled_value ELSE disabled_value END
        AS value
    FROM override_sources AS source, option_flags
    WHERE NOT grouped AND json_extract(source.overrides, '$."' || flag || '"') IN (0, 1)
    UNION ALL
    SELECT
      source.id,
      option_group.option,
      COALESCE(
        (
          SELECT enabled_value
          FROM option_flags
          WHERE option = option_group.option
            AND COALESCE(
              json_extract(source.overrides, '$."' || flag || '"'),
              CASE
              WHEN json_valid(source.upstream_overrides) THEN json_extract(source.upstream_overrides, '$."' || flag || '"')
              WHEN NOT EXISTS (
                SELECT 1 FROM option_flags AS earlier
                WHERE earlier.option = option_group.option
                  AND earlier.priority < option_flags.priority
                  AND json_type(source.overrides, '$."' || earlier.flag || '"') IS NOT NULL
                  AND json_extract(source.overrides, '$."' || earlier.flag || '"') = 1
              ) THEN json_extract(source.upstream_overrides, '$."' || flag || '"')
              ELSE 0
            END,
              default_kind IN ('*', source.upstream_kind)
            ) = 1
          ORDER BY priority
          LIMIT 1
        ),
        option_group.disabled_value
      )
    FROM override_sources AS source, option_flags AS option_group
    WHERE option_group.grouped AND option_group.priority = 1 AND EXISTS (
      SELECT 1
      FROM option_flags
      WHERE option = option_group.option AND json_type(source.overrides, '$."' || flag || '"') IS NOT NULL
    )
  ) AS converted ON converted.source_id = source.id
  WHERE source.upstream_kind IS NOT NULL
  GROUP BY source.id
)
UPDATE upstream_models
SET model_json = CASE
  WHEN converted.options IS NULL THEN json_remove(model_json, '$.flagOverrides')
  ELSE json_set(json_remove(model_json, '$.flagOverrides'), '$.optionOverrides', json(converted.options))
END
FROM override_sources AS source
LEFT JOIN converted_overrides AS converted USING (id)
WHERE source.id = upstream_models.rowid;

WITH option_flags (option, priority, flag, enabled_value, disabled_value, grouped, default_kind) AS (
  VALUES
    ('anthropicMessagesStripBillingAttribution', 1, 'strip-billing-attribution', 'true', 'false', 0, NULL),
    ('anthropicMessagesWebSearch', 1, 'anthropic-messages-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('disableReasoningOnForcedToolChoice', 1, 'disable-reasoning-on-forced-tool-choice', 'true', 'false', 0, NULL),
    ('emptyToolsToolChoiceNone', 1, 'empty-tools-tool-choice-none', 'true', 'false', 0, NULL),
    ('inlineSystem', 1, 'rewrite-mid-conv-system-to-user', '"rewrite-all"', '"keep"', 1, NULL),
    ('inlineSystem', 2, 'rewrite-disallowed-mid-conv-system-to-user', '"rewrite-disallowed"', '"keep"', 1, 'claude-code'),
    ('instructionRole', 1, 'rewrite-developer-to-system', '"system"', '"preserve"', 1, NULL),
    ('instructionRole', 2, 'rewrite-system-to-developer', '"developer"', '"preserve"', 1, 'chatgpt'),
    ('openaiChatCompletionsCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesAgentMessages', 1, 'openai-responses-agent-message-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCollaboration', 1, 'openai-responses-collaboration-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesCompaction', 1, 'openai-responses-compact-shim', '"shim"', '"native"', 1, '*'),
    ('openaiResponsesCompaction', 2, 'openai-responses-compact-decrypt', '"native-decrypt"', '"native"', 1, NULL),
    ('openaiResponsesCustomTools', 1, 'custom-tool-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesImageGeneration', 1, 'openai-responses-image-generation-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesNullUnresolvedFunctionCallNamespace', 1, 'openai-responses-null-unresolved-function-call-namespace', 'true', 'false', 0, NULL),
    ('openaiResponsesStandaloneToolOutput', 1, 'openai-responses-standalone-tool-output-shim', '"shim"', '"native"', 0, NULL),
    ('openaiResponsesStore', 1, 'openai-responses-store-false', '"force-false"', '"preserve"', 0, NULL),
    ('openaiResponsesWebSearch', 1, 'openai-responses-web-search-shim', '"shim"', '"native"', 0, NULL),
    ('streamItemSerialization', 1, 'serialize-stream-items', '"always"', '"auto"', 0, NULL),
    ('stripPromptCacheKey', 1, 'strip-prompt-cache-key', 'true', 'false', 0, NULL),
    ('usageCachedTokensAccounting', 1, 'usage-exclusive-cached-tokens', '"exclusive"', '"auto"', 0, NULL),
    ('vendorDialect', 1, 'vendor-deepseek', '"deepseek"', '"standard"', 1, NULL),
    ('vendorDialect', 2, 'vendor-qwen', '"qwen"', '"standard"', 1, NULL),
    ('vendorDialect', 3, 'vendor-mistral', '"mistral"', '"standard"', 1, NULL)
),
override_sources AS MATERIALIZED (
  SELECT rowid AS id, flag_overrides AS overrides, NULL AS upstream_overrides, kind AS upstream_kind
  FROM upstreams
  WHERE json_valid(flag_overrides)
),
converted_overrides AS (
  SELECT source.id, json_group_object(converted.option, json(converted.value) ORDER BY converted.option) AS options
  FROM override_sources AS source
  JOIN (
    SELECT
      source.id AS source_id,
      option,
      CASE json_extract(source.overrides, '$."' || flag || '"') WHEN 1 THEN enabled_value ELSE disabled_value END
        AS value
    FROM override_sources AS source, option_flags
    WHERE NOT grouped AND json_extract(source.overrides, '$."' || flag || '"') IN (0, 1)
    UNION ALL
    SELECT
      source.id,
      option_group.option,
      COALESCE(
        (
          SELECT enabled_value
          FROM option_flags
          WHERE option = option_group.option
            AND COALESCE(
              json_extract(source.overrides, '$."' || flag || '"'),
              CASE WHEN json_valid(source.upstream_overrides) THEN json_extract(source.upstream_overrides, '$."' || flag || '"') END,
              default_kind IN ('*', source.upstream_kind)
            ) = 1
          ORDER BY priority
          LIMIT 1
        ),
        option_group.disabled_value
      )
    FROM override_sources AS source, option_flags AS option_group
    WHERE option_group.grouped AND option_group.priority = 1 AND EXISTS (
      SELECT 1
      FROM option_flags
      WHERE option = option_group.option AND json_type(source.overrides, '$."' || flag || '"') IS NOT NULL
    )
  ) AS converted ON converted.source_id = source.id
  WHERE source.upstream_kind IS NOT NULL
  GROUP BY source.id
)
UPDATE upstreams
SET flag_overrides = COALESCE(converted.options, '{}')
FROM override_sources AS source
LEFT JOIN converted_overrides AS converted USING (id)
WHERE source.id = upstreams.rowid;

ALTER TABLE upstreams RENAME COLUMN flag_overrides TO option_overrides;
