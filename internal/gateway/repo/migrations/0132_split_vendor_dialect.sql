-- Expand each explicit legacy dialect into its full five-dimensional tuple.
-- The original enum replaced the entire lower-priority dialect: sparse
-- replacement would inherit a mismatched upstream field (for example, a model
-- overriding Mistral with DeepSeek would still inherit Mistral's whitelist).
-- Preserve explicit atomic fields in mixed-version cached or override records
-- and unrelated JSON values. Newly configured atomic combinations remain
-- independent. Legacy plugin projection checks representability separately.

UPDATE upstreams
SET option_overrides = CASE json_extract(option_overrides, '$.vendorDialect')
  WHEN 'deepseek' THEN json_remove(json_insert(
    option_overrides,
    '$.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.openaiChatCompletionsDisableThinkingStyle', 'deepseek-thinking-disabled',
    '$.openaiChatCompletionsJsonSchemaFallback', 'downgrade-json-object',
    '$.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.vendorDialect')
  WHEN 'qwen' THEN json_remove(json_insert(
    option_overrides,
    '$.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.openaiChatCompletionsDisableThinkingStyle', 'qwen-enable-thinking-false',
    '$.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.openaiResponsesDisableThinkingStyle', 'enable-thinking-false'
  ), '$.vendorDialect')
  WHEN 'mistral' THEN json_remove(json_insert(
    option_overrides,
    '$.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.openaiChatCompletionsStrictFieldWhitelist', 'mistral',
    '$.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.vendorDialect')
  WHEN 'standard' THEN json_remove(json_insert(
    option_overrides,
    '$.openaiChatCompletionsMaxTokensParam', 'max_completion_tokens',
    '$.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.vendorDialect')
  ELSE json_remove(option_overrides, '$.vendorDialect')
END
WHERE CASE WHEN json_valid(option_overrides) THEN json_type(option_overrides, '$.vendorDialect') IS NOT NULL ELSE 0 END;

UPDATE upstream_manual_models
SET config_json = CASE json_extract(config_json, '$.optionOverrides.vendorDialect')
  WHEN 'deepseek' THEN json_remove(json_insert(
    config_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'deepseek-thinking-disabled',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'downgrade-json-object',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.optionOverrides.vendorDialect')
  WHEN 'qwen' THEN json_remove(json_insert(
    config_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'qwen-enable-thinking-false',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'enable-thinking-false'
  ), '$.optionOverrides.vendorDialect')
  WHEN 'mistral' THEN json_remove(json_insert(
    config_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'mistral',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.optionOverrides.vendorDialect')
  WHEN 'standard' THEN json_remove(json_insert(
    config_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_completion_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.optionOverrides.vendorDialect')
  ELSE CASE WHEN json_remove(json_extract(config_json, '$.optionOverrides'), '$.vendorDialect') = '{}' THEN json_remove(config_json, '$.optionOverrides') ELSE json_remove(config_json, '$.optionOverrides.vendorDialect') END
END
WHERE CASE WHEN json_valid(config_json) THEN json_type(config_json, '$.optionOverrides.vendorDialect') IS NOT NULL ELSE 0 END;

UPDATE upstream_models
SET model_json = CASE json_extract(model_json, '$.options.vendorDialect')
  WHEN 'deepseek' THEN json_remove(json_insert(
    model_json,
    '$.options.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.options.openaiChatCompletionsDisableThinkingStyle', 'deepseek-thinking-disabled',
    '$.options.openaiChatCompletionsContinuousUsageStats', json('false'),
    '$.options.openaiChatCompletionsJsonSchemaFallback', 'downgrade-json-object',
    '$.options.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.options.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.options.vendorDialect')
  WHEN 'qwen' THEN json_remove(json_insert(
    model_json,
    '$.options.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.options.openaiChatCompletionsDisableThinkingStyle', 'qwen-enable-thinking-false',
    '$.options.openaiChatCompletionsContinuousUsageStats', json('false'),
    '$.options.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.options.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.options.openaiResponsesDisableThinkingStyle', 'enable-thinking-false'
  ), '$.options.vendorDialect')
  WHEN 'mistral' THEN json_remove(json_insert(
    model_json,
    '$.options.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.options.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.options.openaiChatCompletionsContinuousUsageStats', json('false'),
    '$.options.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.options.openaiChatCompletionsStrictFieldWhitelist', 'mistral',
    '$.options.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.options.vendorDialect')
  WHEN 'standard' THEN json_remove(json_insert(
    model_json,
    '$.options.openaiChatCompletionsMaxTokensParam', 'max_completion_tokens',
    '$.options.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.options.openaiChatCompletionsContinuousUsageStats', json('false'),
    '$.options.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.options.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.options.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.options.vendorDialect')
  ELSE json_remove(json_insert(
    model_json,
    '$.options.openaiChatCompletionsMaxTokensParam', 'max_completion_tokens',
    '$.options.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.options.openaiChatCompletionsContinuousUsageStats', json('false'),
    '$.options.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.options.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.options.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.options.vendorDialect')
END
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json, '$.options') = 'object' ELSE 0 END;

UPDATE upstream_models
SET model_json = CASE json_extract(model_json, '$.optionOverrides.vendorDialect')
  WHEN 'deepseek' THEN json_remove(json_insert(
    model_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'deepseek-thinking-disabled',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'downgrade-json-object',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.optionOverrides.vendorDialect')
  WHEN 'qwen' THEN json_remove(json_insert(
    model_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'qwen-enable-thinking-false',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'enable-thinking-false'
  ), '$.optionOverrides.vendorDialect')
  WHEN 'mistral' THEN json_remove(json_insert(
    model_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'mistral',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.optionOverrides.vendorDialect')
  WHEN 'standard' THEN json_remove(json_insert(
    model_json,
    '$.optionOverrides.openaiChatCompletionsMaxTokensParam', 'max_completion_tokens',
    '$.optionOverrides.openaiChatCompletionsDisableThinkingStyle', 'effort-none',
    '$.optionOverrides.openaiChatCompletionsJsonSchemaFallback', 'native',
    '$.optionOverrides.openaiChatCompletionsStrictFieldWhitelist', 'none',
    '$.optionOverrides.openaiResponsesDisableThinkingStyle', 'effort-none'
  ), '$.optionOverrides.vendorDialect')
  ELSE CASE WHEN json_remove(json_extract(model_json, '$.optionOverrides'), '$.vendorDialect') = '{}' THEN json_remove(model_json, '$.optionOverrides') ELSE json_remove(model_json, '$.optionOverrides.vendorDialect') END
END
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json, '$.optionOverrides.vendorDialect') IS NOT NULL ELSE 0 END;
