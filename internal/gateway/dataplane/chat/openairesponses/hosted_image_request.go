package openairesponses

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dataplane/common"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	p "github.com/XiaoMengXinX/Floway-Go/internal/pipeline"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	images "github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	upstream "github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

func prepareEditSources(ctx context.Context, sources []*imageSource, services *common.GatewayServices) (map[*imageSource]*imageSource, error) {
	var headers, compressed sync.Map
	prepare := func(source *imageSource) (*imageSource, error) {
		header := source.data
		if source.lazy != nil {
			lazy := source.lazy.Base64
			read, _ := headers.LoadOrStore(lazySourceKey(lazy), sync.OnceValues(func() ([]byte, error) {
				return common.ReadLazyImageHeaderPrefix(ctx, lazy, common.ImageHeaderSniffBytes, services.FileStore)
			}))
			var err error
			header, err = read.(func() ([]byte, error))()
			if err != nil {
				return nil, err
			}
		}
		mime := common.SniffImageMIMEFromPrefix(header)
		if mime == "" {
			mime = source.mime
		}
		if supported := common.EditSupportedMIME(mime); supported != "" {
			return &imageSource{mime: supported, data: source.data, lazy: source.lazy}, nil
		}
		data := source.data
		var digest string
		if source.lazy != nil {
			lazy := source.lazy.Base64
			if b := common.SingleBinaryBlob(lazy); b != nil {
				if b.TextHash == "" && !b.TextHashPresent {
					return nil, fmt.Errorf("ExternalBlobRef %s has no precomputed textHash", b.FileKey)
				}
				digest = "textHash:" + b.TextHash
			} else {
				var err error
				data, err = common.UnspillLazyImageBytes(ctx, lazy, services.FileStore)
				if err != nil {
					return nil, err
				}
			}
		}
		if digest == "" {
			digest = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
		}
		convert, _ := compressed.LoadOrStore(mime+"\x00"+digest, sync.OnceValues(func() (*imageSource, error) {
			if data == nil && source.lazy != nil {
				var err error
				data, err = common.UnspillLazyImageBytes(ctx, source.lazy.Base64, services.FileStore)
				if err != nil {
					return nil, err
				}
			}
			webp, err := services.ImageProcessor.CompressToWebP(ctx, data, nil)
			return &imageSource{mime: "image/webp", data: webp}, err
		}))
		return convert.(func() (*imageSource, error))()
	}
	unique := make([]*imageSource, 0, len(sources))
	out := make(map[*imageSource]*imageSource)
	for _, source := range sources {
		if _, ok := out[source]; !ok {
			out[source] = nil
			unique = append(unique, source)
		}
	}
	results, err := concurrentMap(unique, func(source *imageSource) (result *imageSource, err error) {
		defer func() {
			if e := recover(); e != nil {
				err = errors.New(hostedErrorMessage(e))
			}
		}()
		return prepare(source)
	})
	if err != nil {
		return nil, err
	}
	for i, source := range unique {
		out[source] = results[i]
	}
	return out, nil
}
func prepareEditRequest(ctx context.Context, sources []*imageSource, config *imageConfig, services *common.GatewayServices) ([]*imageSource, *imageSource, error) {
	all := sources
	if config.mask != nil && !slices.Contains(sources, config.mask) {
		all = append(slices.Clone(sources), config.mask)
	}
	prepared, err := prepareEditSources(ctx, all, services)
	if err != nil {
		return nil, nil, err
	}
	inputs := make([]*imageSource, len(sources))
	for i, source := range sources {
		inputs[i] = prepared[source]
		if inputs[i] == nil {
			return nil, nil, errors.New("Missing prepared image edit source")
		}
	}
	mask := prepared[config.mask]
	if config.mask != nil && mask == nil {
		return nil, nil, errors.New("Missing prepared image edit mask")
	}
	return inputs, mask, nil
}
func buildGenerationsPayload(prompt string, config *imageConfig, stream bool) *j.Object {
	params := j.NewObject(j.M("prompt", prompt), j.M("n", j.Int(1)))
	for _, key := range []string{"size", "quality", "output_format", "background", "moderation", "output_compression"} {
		params.Set(key, config.params.Field(key))
	}
	if stream {
		params.Set("stream", true)
		params.Set("partial_images", config.params.Field("partial_images"))
	}
	return params
}
func preparedToUploadedFile(source *imageSource, name string) *protocol.UploadedFile {
	return &protocol.UploadedFile{Name: name + "." + common.EditFileExt(source.mime), MediaType: source.mime, Bytes: source.data, Lazy: source.lazy}
}
func buildEditsRequest(prompt string, config *imageConfig, sources []*imageSource, mask *imageSource, stream bool) *images.EditsRequest {
	params := buildGenerationsPayload(prompt, config, false)
	params.Set("input_fidelity", config.params.Field("input_fidelity"))
	if stream {
		params.Set("stream", true)
		params.Set("partial_images", config.params.Field("partial_images"))
	}
	req := &images.EditsRequest{Parameters: params}
	for i, source := range sources {
		req.Images = append(req.Images, images.EditsSource{Kind: images.EditsUpload, File: preparedToUploadedFile(source, fmt.Sprintf("image_%d", i))})
	}
	if mask != nil {
		req.Mask = &images.EditsSource{Kind: images.EditsUpload, File: preparedToUploadedFile(mask, "mask")}
	}
	return req
}
func extractEcho(source *j.Object) *j.Object {
	echo := j.NewObject()
	for _, field := range []struct {
		key     string
		allowed []string
	}{{"output_format", allowedOutputFormats}, {"quality", allowedQualities}, {"background", allowedBackgrounds}} {
		v := str(source, field.key)
		if v != "auto" && slices.Contains(field.allowed, v) {
			echo.Set(field.key, v)
		}
	}
	if size, ok := source.String("size"); ok {
		echo.Set("size", size)
	}
	return echo
}

type imageOutcome struct {
	b64           any
	echo, failure *j.Object
	aborted       error
}

func imageFailure(message string, code any, kind string) imageOutcome {
	return imageOutcome{failure: j.NewObject(j.M("message", message), j.M("code", code), j.M("type", kind), j.M("param", nil))}
}
func imageBackendFailure(detail *j.Object, message string, code any) imageOutcome {
	if text, ok := detail.String("message"); ok {
		message = text
	}
	if s, ok := detail.String("code"); ok {
		code = s
	}
	kind, ok := detail.String("type")
	if !ok {
		kind = "image_generation_error"
	}
	return imageFailure(message, code, kind)
}
func imageOutcomeFromOperationError(e *core.OperationError) imageOutcome {
	var code any
	if e.Head.Status >= 500 {
		code = "server_error"
	}
	body := hostedErrorObject(e)
	return imageBackendFailure(obj(body, "error"), fmt.Sprintf("Image backend returned HTTP %d", e.Head.Status), code)
}
func extractImageOutcomeFromResult(result *j.Object) imageOutcome {
	var b64 any
	if data := arr(result, "data"); data.Len() > 0 {
		b64 = hObj(data.At(0)).Field("b64_json")
	}
	if _, plain := b64.(string); !plain {
		return imageBackendFailure(nil, "Image backend response did not contain image bytes.", "server_error")
	}
	return imageOutcome{b64: b64, echo: extractEcho(result)}
}
func imageTerminal(prompt, action string, outcome imageOutcome) hostedOutcome {
	if outcome.aborted != nil {
		return hostedOutcome{aborted: outcome.aborted}
	}
	item := j.NewObject(j.M("type", "image_generation_call"))
	if outcome.failure != nil {
		item.Set("status", "failed")
		item.Set("result", nil)
		item.Set("revised_prompt", prompt)
		item.Set("error", outcome.failure)
	} else {
		item.Set("status", "completed")
		item.Set("action", action)
		item.Set("result", outcome.b64)
		item.Set("revised_prompt", prompt)
		item.Assign(outcome.echo)
	}
	return hostedOutcome{item: item, data: imageReplayInputs(item), completedEvent: outcome.failure == nil}
}
func imageErrorFromStreamEvent(event *j.Object) imageOutcome {
	return imageBackendFailure(obj(event, "error"), "Image backend stream reported an error.", "server_error")
}
func consumeImageStream(ctx context.Context, reader *p.Reader[images.StreamItem], emit func(*j.Object)) (imageOutcome, error) {
	var result imageOutcome
	for entry, err := range reader.All() {
		if err != nil {
			return imageOutcome{}, err
		}
		if entry.Err != nil {
			if common.IsAbortedOperationStreamError(entry.Err) {
				return imageOutcome{aborted: &protocol.StreamError{Kind: protocol.StreamAborted, Cause: common.AbortedOperationStreamReason(entry.Err)}}, nil
			}
			return imageBackendFailure(nil, StreamErrorMessage(entry.Err), "server_error"), nil
		}
		if result.failure != nil {
			continue
		}
		event := entry.Value.Event
		switch {
		case images.IsPartialImageEvent(event):
			idx, ok := j.ReadSafeInteger(event.Field("partial_image_index"))
			if !ok {
				idx = 0
			}
			b64 := event.Field("b64_json")
			if !j.IsText(b64) {
				b64 = ""
			}
			frame := j.NewObject(j.M("type", "response.image_generation_call.partial_image"), j.M("partial_image_index", j.Int(idx)), j.M("partial_image_b64", b64))
			frame.Assign(extractEcho(event))
			emit(frame)
		case images.IsCompletedEvent(event):
			result = imageOutcome{b64: event.Field("b64_json"), echo: extractEcho(event)}
		case images.IsErrorEvent(event):
			result = imageErrorFromStreamEvent(event)
		}
	}
	if ctx.Err() != nil {
		return imageOutcome{aborted: abortedStreamErrorFromSignal(ctx)}, nil
	}
	if result.failure == nil && !j.IsText(result.b64) {
		return imageBackendFailure(nil, "Image backend stream ended without a completed image.", "server_error"), nil
	}
	return result, nil
}
func abortedSlotReturn(ctx context.Context) hostedOutcome {
	return hostedOutcome{aborted: abortedStreamErrorFromSignal(ctx)}
}
func imageServerErrorTerminal(prompt, action string, e any) hostedOutcome {
	return imageTerminal(prompt, action, imageFailure(hostedErrorMessage(e), "server_error", "server_error"))
}

const (
	maxRateLimitRetries = 2
	retryCapMS          = 60000
)

func parseRetryAfterMS(headers p.Headers) float64 {
	for _, name := range []string{"retry-after-ms", "x-ms-retry-after-ms", "retry-after"} {
		raw, ok, err := headers.Get(name)
		if !ok || err != nil {
			continue
		}
		if n := zodx.ToNumber(raw); n > 0 && !math.IsInf(n, 0) {
			if name == "retry-after" {
				return n * 1000
			}
			return n
		}
		if name == "retry-after" {
			if date, ok := upstream.ParseDate(raw); ok {
				if wait := date.UnixMilli() - time.Now().UnixMilli(); wait > 0 {
					return float64(wait)
				}
			}
		}
	}
	return 0
}
func imageRetryDelay(headers p.Headers, retry int) time.Duration {
	ms := parseRetryAfterMS(headers)
	if ms == 0 {
		ms = 1000 * math.Exp2(float64(retry)) * (1 + rand.Float64()*0.25)
	}
	// A zero delay signals a completed attempt.
	return max(time.Nanosecond, time.Duration(min(ms, retryCapMS)*float64(time.Millisecond)))
}
func imageAttempt(r *hostedRound, op core.ProtocolOp, req p.Record, retry int, emit func(*j.Object)) (imageOutcome, time.Duration, error) {
	result, release, err := r.openSubRequest(op, req)
	if err != nil {
		return imageOutcome{}, 0, err
	}
	var reader *p.Reader[images.StreamItem]
	defer func() {
		release()
		if reader != nil {
			reader.Discard()
		}
	}()
	if result.OK() {
		if stream, ok := p.AsStream[images.StreamItem](result.Value.Body); ok {
			reader, err = stream.Open(r.scope)
			if err != nil {
				return imageOutcome{}, 0, err
			}
			outcome, err := consumeImageStream(r.ctx, reader, emit)
			return outcome, 0, err
		}
		return extractImageOutcomeFromResult(hObj(result.Value.Body)), 0, nil
	}
	e := core.OperationErrorOf(result)
	switch e.Kind {
	case core.FailureAborted:
		return imageOutcome{aborted: &protocol.StreamError{Kind: protocol.StreamAborted, Cause: e.Cause}}, 0, nil
	case core.FailureTransport:
		return imageOutcome{}, 0, e.Cause
	}
	if e.Head.Status == 429 && retry < maxRateLimitRetries {
		return imageOutcome{}, imageRetryDelay(e.Head.Headers, retry), nil
	}
	return imageOutcomeFromOperationError(e), 0, nil
}
func runImageSubRequestWithRetries(r *hostedRound, config *imageConfig, prompt, action string, sources []*imageSource, emit func(*j.Object)) (out hostedOutcome) {
	defer func() {
		if e := recover(); e != nil {
			out = imageServerErrorTerminal(prompt, action, e)
		}
		if r.ctx.Err() != nil {
			out = abortedSlotReturn(r.ctx)
		}
	}()
	if r.ctx.Err() != nil {
		return abortedSlotReturn(r.ctx)
	}
	partials, _ := j.ReadSafeInteger(config.params.Field("partial_images"))
	var payload any
	op := core.OpenAIImagesGenerations
	if action == "edit" {
		prepared, mask, err := prepareEditRequest(r.ctx, sources, config, r.services)
		if err != nil {
			return imageServerErrorTerminal(prompt, action, err)
		}
		op = core.OpenAIImagesEdits
		payload = buildEditsRequest(prompt, config, prepared, mask, partials > 0)
	} else {
		payload = buildGenerationsPayload(prompt, config, partials > 0)
	}
	req := p.NewRecord(core.InboundHTTPHeaders.Of(nil), common.ModelID.Of(config.model), core.Payload.Of(payload))
	for retry := 0; ; retry++ {
		result, wait, err := imageAttempt(r, op, req, retry, emit)
		if err != nil {
			return imageServerErrorTerminal(prompt, action, err)
		}
		if wait == 0 {
			return imageTerminal(prompt, action, result)
		}
		select {
		case <-r.ctx.Done():
			return abortedSlotReturn(r.ctx)
		case <-time.After(wait):
		}
	}
}
