package copilot

import (
	"context"
	"encoding/base64"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"weak"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
)

var claudeVersion = regexp.MustCompile("^claude-[a-z]+-([0-9]+)(?:[.-]([0-9]{1,3}))?(?:-|$)")

func parseClaudeVersion(id string) []string {
	return claudeVersion.FindStringSubmatch(StripClaudeDateSuffix(id))
}

func limits(long, area float64) platform.SizeLimits {
	return platform.SizeLimits{MaxLongEdge: &long, MaxArea: &area}
}

var standardCaps = limits(1568, 1176000)
var highCaps = limits(2576, 3588000)

func ClaudeImageCaps(id string) platform.SizeLimits {
	if versionAtLeast(parseClaudeVersion(id), 4, 7) {
		return highCaps
	}
	return standardCaps
}

func TargetSizeForOpenAI(id string) platform.SizeLimits {
	caps := limits(2048, 2560000)
	suffix, gpt41 := strings.CutPrefix(id, "gpt-4.1")
	suffix = strings.TrimPrefix(suffix, "-")
	switch {
	case strings.HasPrefix(id, "gemini"):
		caps.MaxArea = nil
	case strings.HasPrefix(id, "gpt-4o"), gpt41 && !strings.HasPrefix(suffix, "mini") && !strings.HasPrefix(suffix, "nano"), strings.HasPrefix(id, "gpt-5-mini"):
		short := 768.
		caps.MaxShortEdge = &short
		caps.MaxArea = nil
	}
	return caps
}

func compressImage(ctx context.Context, s string, url bool, caps platform.SizeLimits, processor platform.ImageProcessor) (string, error) {
	data := s
	if url {
		image, ok := common.ParseBase64ImageDataURL(s)
		if !ok {
			return s, nil
		}
		data = image.Base64
	}
	b, err := j.DecodeForgivingBase64(data)
	if err != nil {
		return "", err
	}
	var target *platform.ImageSize
	if size, ok := platform.DetectImageSize(b); ok {
		fit := platform.FitWithin(size, caps)
		target = &fit
	}
	webp, err := processor.CompressToWebP(ctx, b, target)
	if err != nil {
		return "", err
	}
	encoded := base64.StdEncoding.EncodeToString(webp)
	if url {
		return "data:image/webp;base64," + encoded, nil
	}
	return encoded, nil
}

// The compression mark belongs to the part itself, not to copies of it.
var compressedURLs sync.Map

func markCompressed(part *j.Object, s string) {
	key := weak.Make(part)
	compressedURLs.Store(key, s)
	runtime.AddCleanup(part, func(key weak.Pointer[j.Object]) { compressedURLs.Delete(key) }, key)
}

type imageJob struct {
	part   *j.Object
	input  any
	result string
}

func (job *imageJob) rewrite(op core.ProtocolOp) {
	switch op {
	case core.OpenAIResponses:
		job.part.Set("image_url", job.result)
		markCompressed(job.part, job.result)
	case core.OpenAIChatCompletions:
		job.part.Set("image_url", with(child(job.part, "image_url"), "url", job.result))
	default:
		job.part.Set("source", j.NewObject(j.M("type", "base64"), j.M("media_type", "image/webp"), j.M("data", job.result)))
	}
}

func collectImages(body *j.Object, op core.ProtocolOp) (*j.Object, []*imageJob) {
	var jobs []*imageJob
	visit := func(b *j.Object) *j.Object {
		var input any
		switch op {
		case core.OpenAIChatCompletions:
			input = child(b, "image_url").Field("url")
			if b.Field("type") != "image_url" || !j.IsText(input) {
				return b
			}
			if ok, _ := common.IsBase64ImageDataURL(input); !ok {
				return b
			}
		case core.OpenAIResponses:
			input = b.Field("image_url")
			if b.Field("type") != "input_image" || !j.IsText(input) {
				return b
			}
			if ok, _ := common.IsBase64ImageDataURL(input); !ok {
				return b
			}
			if v, ok := compressedURLs.Load(weak.Make(b)); ok && v == input {
				return b
			}
		default:
			src := child(b, "source")
			if b.Field("type") != "image" || src.Field("type") != "base64" {
				return b
			}
			input = src.Field("data")
		}
		next := b.ShallowCopy()
		jobs = append(jobs, &imageJob{part: next, input: input})
		return next
	}
	key := "messages"
	if op == core.OpenAIResponses {
		key = "input"
	}
	out := mapIfChanged(body, key, func(m *j.Object) *j.Object {
		field := "content"
		if op == core.OpenAIResponses {
			field = itemPartKey(m)
			if field == "" {
				return m
			}
		}
		return mapIfChanged(m, field, func(b *j.Object) *j.Object {
			if op == core.AnthropicMessages && b.Field("type") == "tool_result" {
				return mapIfChanged(b, "content", visit)
			}
			return visit(b)
		})
	})
	return out, jobs
}

func CompressImages(ctx context.Context, body *j.Object, id string, op core.ProtocolOp, processor platform.ImageProcessor, store j.BlobStore) (*j.Object, error) {
	if op == core.AnthropicMessagesCountTokens {
		op = core.AnthropicMessages
	}
	out, jobs := collectImages(body, op)
	if len(jobs) == 0 {
		return body, nil
	}
	caps := TargetSizeForOpenAI(id)
	if op == core.AnthropicMessages {
		caps = ClaudeImageCaps(id)
	}
	var blobs j.BlobCache
	var memo sync.Map
	done := make(chan error, len(jobs))
	for _, job := range jobs {
		go func() {
			s, err := j.UnspillText(ctx, job.input, store, &blobs)
			if err != nil {
				done <- err
				return
			}
			run, _ := memo.LoadOrStore(s, sync.OnceValues(func() (string, error) { return compressImage(ctx, s, op != core.AnthropicMessages, caps, processor) }))
			job.result, err = run.(func() (string, error))()
			done <- err
		}()
	}
	for range jobs {
		if err := <-done; err != nil {
			return nil, err
		}
	}
	for _, job := range jobs {
		job.rewrite(op)
	}
	return out, nil
}
