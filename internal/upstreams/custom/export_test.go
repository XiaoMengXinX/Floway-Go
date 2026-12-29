package custom

var (
	TestFilterDef          = filterInboundHeadersDef(false)
	TestAnthropicFilterDef = filterInboundHeadersDef(true)
	TestGeminiDef          = normalizeGeminiModelDef
	TestOperations         = operations
)
