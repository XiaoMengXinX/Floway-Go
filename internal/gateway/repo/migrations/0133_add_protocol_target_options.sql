-- Keep existing explicit cached target choices; only fill absent keys.
UPDATE upstream_models
SET model_json = json_insert(model_json,
  '$.options.openaiChatCompletionsTargetProtocol','auto',
  '$.options.openaiResponsesTargetProtocol','auto',
  '$.options.anthropicMessagesTargetProtocol','auto',
  '$.options.geminiGenerateContentTargetProtocol','auto')
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json,'$.options')='object' ELSE 0 END;
