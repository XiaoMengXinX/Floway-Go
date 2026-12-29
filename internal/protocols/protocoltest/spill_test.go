package protocoltest_test

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/anthropicmessages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/geminigeneratecontent"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaichatcompletions"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openairesponses"
)

func under(prefix string, paths []string) []string {
	out := make([]string, len(paths))
	for i, path := range paths {
		out[i] = prefix + "." + path
	}
	return out
}

func TestSpillSchemas(t *testing.T) {
	parts := strings.Fields("text refusal image_url file_data file_url audio_url")
	item := slices.Concat(
		strings.Fields("content output output.image_url output[].stdout output[].stderr input summary[].text results[].text tools[].input_image_mask.image_url code result revised_prompt outputs[].logs outputs[].url operation.diff error"),
		under("content[]", parts), under("output[]", parts))
	gemini := strings.Fields("text inlineData.data fileData.fileUri functionResponse.parts[].inlineData.data")
	contents := under("contents[].parts[]", gemini)
	generate := slices.Concat(contents, under("systemInstruction.parts[]", gemini))
	source := strings.Fields("source.data source.url source.content source.content[].text source.content[].source.data source.content[].source.url")
	block := slices.Concat(strings.Fields("text thinking content content[].text content[].content[].text"), source, under("content[]", source))
	for _, tc := range []struct {
		name     string
		schema   *jsonx.SpillSchema
		allowed  []string
		excluded string
	}{
		{"responses-item", openairesponses.ItemSpillSchema, item,
			"content.text content[].stdout content[].file_id output.text output[].url outputs outputs[].text arguments metadata.text"},
		{"responses", openairesponses.PayloadSpillSchema, slices.Concat(strings.Fields("instructions input tools[].input_image_mask.image_url"), under("input[]", item)),
			"input[] input.content input[].arguments tools.input_image_mask.image_url model"},
		{"chat", openaichatcompletions.PayloadSpillSchema, slices.Concat(
			strings.Fields("prediction.content prediction.content[].text"),
			under("messages[]", strings.Fields("content content[].text content[].refusal content[].image_url.url content[].input_audio.data content[].file.file_data refusal reasoning reasoning_text reasoning_content tool_calls[].custom.input"))),
			"prediction.content[].refusal messages[].content[].image_url messages[].tool_calls[].function.arguments messages.content"},
		{"edits", openaiimages.EditsSpillSchema, strings.Fields("images[].image_url mask.image_url"),
			"prompt images.image_url images[].file_id mask[].image_url mask.file_id"},
		{"generate", geminigeneratecontent.PayloadSpillSchema, generate,
			"contents.parts[].text contents[].parts[].functionResponse.parts[].text systemInstruction[].parts[].text"},
		{"count", geminigeneratecontent.CountTokensSpillSchema, slices.Concat(contents, under("generateContentRequest", generate)),
			"systemInstruction.parts[].text generateContentRequest.contents[].parts[].fileData.data"},
		{"anthropic", anthropicmessages.PayloadSpillSchema, slices.Concat(strings.Fields("system system[].text messages[].content"), under("messages[].content[]", block)),
			"messages[].content[].content[].content messages[].content[].content[].thinking messages[].content[].source.content[].source.content messages[].content[].content[].content[].source.data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := spillPaths(tc.schema, "")
			slices.Sort(got)
			slices.Sort(tc.allowed)
			if !slices.Equal(got, tc.allowed) {
				t.Errorf("spill paths = %v, want %v", got, tc.allowed)
			}
			for _, path := range tc.allowed {
				checkSpill(t, tc.schema, path, true)
			}
			for _, path := range strings.Fields(tc.excluded) {
				checkSpill(t, tc.schema, path, false)
			}
		})
	}
}

func spillPaths(node *jsonx.SpillSchema, path string) []string {
	var paths []string
	if node.AllowsText() {
		paths = append(paths, path)
	}
	if node.Items != nil {
		paths = append(paths, spillPaths(node.Items, path+"[]")...)
	}
	for key, child := range node.Fields {
		paths = append(paths, spillPaths(child, strings.TrimPrefix(path+"."+key, "."))...)
	}
	return paths
}

func checkSpill(t *testing.T, schema *jsonx.SpillSchema, path string, want bool) {
	t.Helper()
	var value jsonx.Value = strings.Repeat("文\n\"", 256)
	for _, key := range slices.Backward(strings.Split(path, ".")) {
		if field, array := strings.CutSuffix(key, "[]"); array {
			key = field
			value = jsonx.NewArray(value)
		}
		value = jsonx.NewObject(jsonx.M(key, value), jsonx.M("type", "unknown"))
	}
	wire, err := jsonx.Encode(value)
	if err != nil {
		t.Fatal(err)
	}
	store := spillStore{}
	threshold := 64
	parser := jsonx.NewSpillParser(t.Context(), jsonx.SpillOptions{
		Schema: schema, Store: store, ThresholdBytes: &threshold,
		AllocateFileKey: func(jsonx.BlobEncoding) (string, error) { return strconv.Itoa(len(store)), nil },
	})
	if err := parser.Feed(wire); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	parsed, err := parser.Finish()
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if jsonx.ContainsLazyText(parsed) != want {
		t.Errorf("%s: want spilled = %v", path, want)
	}
	restored, err := jsonx.UnspillAll(t.Context(), parsed, store, nil)
	if err != nil || !jsonx.Equal(restored, value) {
		t.Errorf("%s: round trip failed: %v", path, err)
	}
}

type spillStore map[string][]byte

func (s spillStore) PutStream(_ context.Context, key string, r io.Reader) error {
	data, err := io.ReadAll(r)
	s[key] = data
	return err
}
func (s spillStore) Get(_ context.Context, key string) ([]byte, error) { return s[key], nil }
func (s spillStore) GetStream(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(s[key])), nil
}
