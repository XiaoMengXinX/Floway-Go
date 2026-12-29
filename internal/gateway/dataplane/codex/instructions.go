package codex

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

const upstreamBaseSlug = "gpt-6.3-astra"
const upstreamOpening = "You are Codex, an agent based on GPT-6. You and the user share a workspace, and your job is to collaborate with them until their intended goal is completely handled."

type rewrite struct{ Label, Target, Replacement string }

//go:embed body_rewrites.json
var bodyRewrites []byte

func replaceExactOnce(s string, r rewrite) (string, error) {
	before, after, found := strings.Cut(s, r.Target)
	if !found {
		return "", fmt.Errorf("Bundled %q instructions_template no longer contains expected passage (%s); re-audit synthesized-base-instructions.ts.", upstreamBaseSlug, r.Label)
	}
	if strings.Contains(after, r.Target) {
		return "", fmt.Errorf("Bundled %q instructions_template matched passage (%s) more than once; tighten the anchor in synthesized-base-instructions.ts.", upstreamBaseSlug, r.Label)
	}
	return before + r.Replacement + after, nil
}

func buildSynthesizedBody() string {
	var flagship CatalogModel
	if models := array(bundled, "models"); models.Len() > 0 {
		flagship, _ = models.At(0).(CatalogModel)
	}
	slug, ok := flagship.String("slug")
	if !ok {
		slug = "none"
	}
	if slug != upstreamBaseSlug {
		panic(fmt.Sprintf("Expected bundled Codex catalog flagship %q, found %q. Review the new upstream instructions_template and update synthesized-base-instructions.ts.", upstreamBaseSlug, slug))
	}
	upstream := text(object(flagship, "model_messages"), "instructions_template")
	result, ok := strings.CutPrefix(upstream, upstreamOpening)
	if !ok {
		panic(fmt.Sprintf("Bundled %q instructions_template no longer starts with the expected opening sentence; re-audit synthesized-base-instructions.ts.", upstreamBaseSlug))
	}
	var rewrites []rewrite
	if err := json.Unmarshal(bodyRewrites, &rewrites); err != nil {
		panic(err)
	}
	for _, r := range rewrites {
		next, err := replaceExactOnce(result, r)
		if err != nil {
			panic(err)
		}
		result = next
	}
	return result
}

var body = buildSynthesizedBody()

func SynthesizedBaseInstructions(modelID, displayName string) string {
	identity := "You are powered by the model \"" + modelID + "\"."
	if modelID != displayName {
		identity = "You are powered by the model named \"" + displayName + "\". The exact model ID is \"" + modelID + "\"."
	}
	return "You are Codex, an agent running in the Codex CLI. " + identity + " You and the user share a workspace, and your job is to collaborate with them until their intended goal is completely handled." + body
}
