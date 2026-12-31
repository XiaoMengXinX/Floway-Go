-- Fill missing options on existing cached models without overriding user choices.
UPDATE upstream_models
SET model_json = json_insert(
  model_json,
  '$.options.usageReasoningTokensAccounting', 'auto',
  '$.options.forceBreakPrefixCache', json('false'),
  '$.options.mergeConsecutiveSameRole', json('false'),
  '$.options.minMaxTokens', 0,
  '$.options.budgetToEffortThresholds', json('{"lowMax":2048,"mediumMax":8192,"highMax":32768}')
)
WHERE CASE WHEN json_valid(model_json) THEN json_type(model_json,'$.options')='object' ELSE 0 END;
