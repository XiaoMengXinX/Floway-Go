UPDATE upstream_models
SET model_json = json_insert(
  model_json,
  '$.options.openaiChatCompletionsToolResultMedia', 'hoist-to-user',
  '$.options.anthropicMessagesFallbackMaxTokens', json('{"preset":"auto"}'),
  '$.options.geminiGenerateContentMissingThoughtSignature', 'skip-sentinel'
)
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json,'$.options')='object' ELSE 0 END;
