package images

import (
	"sync/atomic"
	"time"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/openaiimages"
	chat "github.com/XiaoMengXinX/Floway-Go/internal/translate/protocols/openaichatcompletions"
)

func prefix(operation string) string {
	if operation == "edit" {
		return "image_edit"
	}
	return "image_generation"
}

func OpenAIImagesResultToProtocolFrames(result *jsonx.Object, operation string) ([]Frame, error) {
	var frames []Frame
	for _, v := range array(result, "data").All() {
		item, err := common.ReadableObject(v, "b64_json")
		if err != nil {
			return nil, err
		}
		data := text(item, "b64_json")
		if data == "" {
			continue
		}
		event := jsonx.NewObject(jsonx.M("type", prefix(operation)+".completed"), jsonx.M("b64_json", data))
		event.Define("created_at", result.Field("created"))
		for _, key := range []string{"background", "output_format", "size", "quality"} {
			event.Set(key, result.Field(key))
		}
		frames = append(frames, common.EventFrame(event))
	}
	if len(frames) == 0 {
		return nil, nil
	}
	frames[len(frames)-1].Event.Set("usage", result.Field("usage"))
	return append(frames, common.DoneFrame[*jsonx.Object]()), nil
}

func imageValue(mime, data string) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("mimeType", mime), jsonx.M("b64Json", data))
}

func record(kind string, value *jsonx.Object) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("type", kind), jsonx.M(kind, value))
}

func failure(status int64, message, kind, code string) *jsonx.Object {
	payload := jsonx.NewObject(jsonx.M("message", message), jsonx.M("type", kind), jsonx.M("code", code))
	return jsonx.NewObject(jsonx.M("type", "error"), jsonx.M("status", jsonx.Int(status)), jsonx.M("error", payload))
}

func ReadOpenAIEvents(frames Frames) Records {
	return func(yield func(*jsonx.Object, error) bool) {
		var usage *jsonx.Object
		completed := false
		for frame, err := range frames {
			if err != nil {
				yield(nil, err)
				return
			}
			if frame.Done {
				break
			}
			event := frame.Event
			if openaiimages.IsErrorEvent(event) {
				yield(record("error", chat.ErrorFromEvent(event)), nil)
				return
			}
			partial := openaiimages.IsPartialImageEvent(event)
			if !partial && !openaiimages.IsCompletedEvent(event) {
				continue
			}
			if data := text(event, "b64_json"); data != "" {
				image := imageValue(OutputFormatToMIME(text(event, "output_format")), data)
				if partial {
					index, _ := jsonx.ReadSafeInteger(event.Field("partial_image_index"))
					if !yield(jsonx.NewObject(jsonx.M("type", "partial-image"), jsonx.M("index", jsonx.Int(index)), jsonx.M("image", image)), nil) {
						return
					}
				} else {
					completed = true
					if !yield(record("image", image), nil) {
						return
					}
				}
			}
			if !partial {
				if u := object(event, "usage"); u != nil {
					if counts := fromOpenAIUsage(u); counts.Len() > 0 {
						usage = counts
					}
				}
			}
		}
		if !completed {
			yield(failure(502, "Image upstream stream ended without a completed image.", "server_error", "bad_gateway"), nil)
		} else if usage != nil {
			yield(record("usage", usage), nil)
		}
	}
}

// RouteOptions supplies the creation time in Unix seconds. Without Created,
// the first pull of the response stream samples Now or the system clock.
type RouteOptions struct {
	Created *int64
	Now     func() time.Time
}

type OpenAIEventOptions struct {
	RouteOptions
	Operation string
	Echo      Echo
}

func (o OpenAIEventOptions) timestamp() int64 {
	if o.Created != nil {
		return *o.Created
	}
	if o.Now != nil {
		return o.Now().Unix()
	}
	return time.Now().Unix()
}

func (o OpenAIEventOptions) imageEvent(image *jsonx.Object, index jsonx.Value, created int64) *jsonx.Object {
	kind := prefix(o.Operation)
	var event *jsonx.Object
	if index != nil {
		event = jsonx.NewObject(jsonx.M("type", kind+".partial_image"), jsonx.M("partial_image_index", index))
	} else {
		event = jsonx.NewObject(jsonx.M("type", kind+".completed"))
	}
	event.Set("b64_json", image.Field("b64Json"))
	event.Set("created_at", jsonx.Int(created))
	putString(event, "background", o.Echo.Background)
	format := MIMEToOutputFormat(text(image, "mimeType"))
	if format == "" {
		format = o.Echo.OutputFormat
	}
	putString(event, "output_format", format)
	putString(event, "size", o.Echo.Size)
	if o.Echo.Quality != nil {
		event.Set("quality", *o.Echo.Quality)
	}
	return event
}

func finalEvent(yield func(Frame, error) bool, event *jsonx.Object) {
	if yield(common.EventFrame(event), nil) {
		yield(common.DoneFrame[*jsonx.Object](), nil)
	}
}

func WriteOpenAIEvents(records Records, options OpenAIEventOptions) Frames {
	var consumed atomic.Bool
	return func(yield func(Frame, error) bool) {
		if consumed.Swap(true) {
			return
		}
		created := options.timestamp()
		var images []*jsonx.Object
		var usage *jsonx.Object
		for item, err := range records {
			if err != nil {
				yield(Frame{}, err)
				return
			}
			switch item.Field("type") {
			case "partial-image":
				event := options.imageEvent(object(item, "image"), item.Field("index"), created)
				if !yield(common.EventFrame(event), nil) {
					return
				}
			case "image":
				images = append(images, object(item, "image"))
			case "usage":
				usage = object(item, "usage")
			case "error":
				finalEvent(yield, record("error", chat.ErrorFromIR(object(item, "error"))))
				return
			}
		}
		if len(images) == 0 {
			payload := jsonx.NewObject(
				jsonx.M("message", "Translated image result did not contain inline image data."),
				jsonx.M("type", "server_error"), jsonx.M("code", "bad_gateway"))
			finalEvent(yield, record("error", payload))
			return
		}
		for i, img := range images {
			event := options.imageEvent(img, nil, created)
			if i == len(images)-1 && usage != nil {
				if u := toOpenAIUsage(usage); u.Len() != 0 {
					event.Set("usage", u)
				}
			}
			if !yield(common.EventFrame(event), nil) {
				return
			}
		}
		yield(common.DoneFrame[*jsonx.Object](), nil)
	}
}
