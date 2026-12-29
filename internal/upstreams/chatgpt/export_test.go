package chatgpt

import (
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
)

var Stages = map[string]p.StepDef{
	"chatgptLoadAccountStage":                           loadAccount,
	"chatgptAuthenticateRequestStage":                   authenticate,
	"chatgptCaptureQuotaStage":                          captureQuota,
	"chatgptCheckImagePlanStage":                        checkImagePlan,
	"chatgptOpenAIResponsesDeriveContextStage":          deriveContext,
	"chatgptOpenAIResponsesShapePayloadStage":           shapePayload,
	"chatgptOpenAIResponsesLiteMembraneStage":           liteMembrane,
	"chatgptOpenAIResponsesRestoreResponsesOutputStage": restoreOutput,
	"chatgptOpenAIResponsesEnsureSseContentTypeStage":   ensureSSE,
}

var ParseSourceExpiryIn = parseSourceExpiry

func CaptureLogs(fn func(string, ...any)) func() {
	old := logMessage
	logMessage = fn
	return func() { logMessage = old }
}

func SetRandomUUID(fn func() string) func() {
	old := randomUUID
	randomUUID = fn
	return func() { randomUUID = old }
}

var _ = j.NewObject
