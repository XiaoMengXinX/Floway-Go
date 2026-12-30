package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

// jsonName converts the name of a struct field, such as "UpstreamIDs" to
// "upstreamIds".
func jsonName(field string) string {
	words := nameWord.FindAllString(field, -1)
	for i, word := range words {
		word = strings.ToLower(word)
		if i > 0 {
			word = strings.ToUpper(word[:1]) + word[1:]
		}
		words[i] = word
	}
	return strings.Join(words, "")
}

var nameWord = regexp.MustCompile(`OpenAI|AI|API|IDs|ID|IQ|JSON|SHA256|TTFT|TPOT|MS|US|OK|URL|[A-Z][a-z0-9]*`)

// optionalFields are absent rather than null if nil.
var optionalFields = map[string]bool{"APIKey.LastUsedAt": true, "AgentSetupMutation.Record": true, "PerformanceQuerySlice.Total": true}

type objectForm interface{ Object() *jsonx.Object }

// jsonForm converts a Go result to the value that the reference returns.
func jsonForm(v reflect.Value) any {
	if !v.IsValid() {
		return nil
	}
	if (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface || v.Kind() == reflect.Slice || v.Kind() == reflect.Map) && v.IsNil() {
		return nil
	}
	switch value := v.Interface().(type) {
	case objectForm:
		return value.Object()
	case *jsonx.Object, *jsonx.Array, jsonx.Number, jsonx.LazyText, []byte, string, bool:
		return value
	}
	if v.Interface() == jsonx.Undefined {
		return jsonx.Undefined
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		return jsonForm(v.Elem())
	case reflect.Slice:
		array := jsonx.NewArray()
		for i := range v.Len() {
			array.Append(jsonForm(v.Index(i)))
		}
		return array
	case reflect.Map:
		object := jsonx.NewObject()
		for _, key := range v.MapKeys() {
			object.Set(fmt.Sprint(key.Interface()), jsonForm(v.MapIndex(key)))
		}
		return object
	case reflect.Struct:
		object := jsonx.NewObject()
		addFields(object, v)
		return object
	}
	return testvec.Normalize(v.Interface())
}

func addFields(object *jsonx.Object, v reflect.Value) {
	for i := range v.NumField() {
		field := v.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		if field.Anonymous {
			embedded := v.Field(i)
			if embedded.Kind() == reflect.Pointer {
				embedded = embedded.Elem()
			}
			addFields(object, embedded)
			continue
		}
		if optionalFields[v.Type().Name()+"."+field.Name] && v.Field(i).IsNil() {
			continue
		}
		object.Set(jsonName(field.Name), jsonForm(v.Field(i)))
	}
}

var argumentConverters map[reflect.Type]func(any) any

func init() {
	argumentConverters = map[reflect.Type]func(any) any{
		reflect.TypeFor[ManualModelRow](): func(v any) any {
			return ManualModelRows([]*jsonx.Object{v.(*jsonx.Object)})[0]
		},
		reflect.TypeFor[accesscontrol.AccessRecordInput](): func(v any) any { return accesscontrol.RecordInputOf(v.(*jsonx.Object)) },
		reflect.TypeFor[contracts.UserPreferences](): func(v any) any {
			return must(contracts.ParseUserPreferences(v))
		},
		reflect.TypeFor[contracts.ClientSettingsOverrides](): func(v any) any {
			return must(contracts.ParseClientSettingsOverrides(v))
		},
		reflect.TypeFor[contracts.WebSearchConfig](): func(v any) any {
			config := v.(*jsonx.Object)
			apiKey := func(backend string) string {
				settings, _ := config.Object(backend)
				key, _ := settings.String("apiKey")
				return key
			}
			backend, _ := config.String("backend")
			return contracts.WebSearchConfig{
				Backend: backend, TavilyAPIKey: apiKey("tavily"), MicrosoftWebIQAPIKey: apiKey("microsoftWebIq"), JinaAPIKey: apiKey("jina"),
				PassthroughOpenAISearch: goForm(config.Field("passthroughOpenAiSearch"), reflect.TypeFor[contracts.PassthroughSearch]()).
					Interface().(contracts.PassthroughSearch),
			}
		},
		reflect.TypeFor[contracts.AliasTarget](): func(v any) any {
			id, _ := v.(*jsonx.Object).String("target_model_id")
			rules, _ := v.(*jsonx.Object).Object("rules")
			return contracts.AliasTarget{TargetModelID: id, Rules: rules}
		},
	}
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

// goForm converts an argument of the reference to the type of a Go parameter.
// What the reference omits stays zero.
func goForm(value any, t reflect.Type) reflect.Value {
	target := reflect.New(t).Elem()
	if t == reflect.TypeFor[OverviewBucket]() && value == "all" {
		return target
	}
	if convert := argumentConverters[t]; convert != nil {
		target.Set(reflect.ValueOf(convert(value)))
		return target
	}
	if t.Kind() == reflect.Struct && strings.HasPrefix(t.Name(), "Optional[") {
		if value != jsonx.Undefined {
			target.FieldByName("Set").SetBool(true)
			target.FieldByName("Value").Set(goForm(value, target.FieldByName("Value").Type()))
		}
		return target
	}
	if value == jsonx.Undefined || value == nil {
		return target
	}
	if source := reflect.ValueOf(value); source.Type().AssignableTo(t) {
		target.Set(source)
		return target
	}
	switch t.Kind() {
	case reflect.Pointer:
		target.Set(reflect.New(t.Elem()))
		target.Elem().Set(goForm(value, t.Elem()))
	case reflect.String:
		target.SetString(value.(string))
	case reflect.Int, reflect.Int64:
		target.SetInt(int64(value.(jsonx.Number).Float64()))
	case reflect.Float64:
		target.SetFloat(value.(jsonx.Number).Float64())
	case reflect.Slice:
		array := value.(*jsonx.Array)
		target.Set(reflect.MakeSlice(t, array.Len(), array.Len()))
		for i, item := range array.All() {
			target.Index(i).Set(goForm(item, t.Elem()))
		}
	case reflect.Struct:
		setFields(target, value.(*jsonx.Object))
	default:
		panic(fmt.Sprintf("cannot convert %T to %s", value, t))
	}
	return target
}

func setFields(target reflect.Value, object *jsonx.Object) {
	for i := range target.NumField() {
		field := target.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		if field.Anonymous {
			setFields(target.Field(i), object)
			continue
		}
		if member, ok := object.Get(jsonName(field.Name)); ok {
			target.Field(i).Set(goForm(member, field.Type))
		}
	}
}

// realCell is a cell with storage class REAL.
func realCell(value float64) *jsonx.Object {
	return jsonx.NewObject(jsonx.M("$real", jsonx.Float(value)))
}

// matcher adapts a function to [testvec.Matcher].
type matcher func(got any) string

func (m matcher) Match(got any) string { return m(got) }

var isoTimePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

func matchNow(got any) string {
	if text, ok := got.(string); !ok || !isoTimePattern.MatchString(text) {
		return fmt.Sprintf("got %v, want a time", got)
	}
	return ""
}

// matchDigest compares text or bytes with a digest.
func matchDigest(digest *jsonx.Object) matcher {
	return func(got any) string {
		var data []byte
		switch got := got.(type) {
		case string:
			data = []byte(got)
		case []byte:
			data = got
		default:
			return fmt.Sprintf("got %T, want text or bytes", got)
		}
		hash := sha256.Sum256(data)
		want, _ := digest.String("sha256")
		if length, _ := digest.Number("byteLength"); length.Float64() != float64(len(data)) || want != hex.EncodeToString(hash[:]) {
			return fmt.Sprintf("got %d bytes with hash %x, want %s bytes with %s", len(data), hash, length, want)
		}
		return ""
	}
}

var scenarioMarkers = testvec.Markers{"$bucketForHour": bucketForHour,
	"$real": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		number, _ := marker.Number("$real")
		return realCell(number.Float64()), nil
	},
	"$now": func(*testvec.Decoder, *jsonx.Object) (any, error) { return matcher(matchNow), nil },
	"$digest": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		digest, _ := marker.Object("$digest")
		return matchDigest(digest), nil
	},
	"$mutations": func(_ *testvec.Decoder, marker *jsonx.Object) (any, error) {
		mutations, _ := marker.Array("$mutations")
		return mutations, nil
	},
	"$map": func(d *testvec.Decoder, marker *jsonx.Object) (any, error) {
		entries, _ := marker.Array("$map")
		object := jsonx.NewObject()
		for _, entry := range entries.All() {
			value, err := d.Decode(entry.(*jsonx.Array).At(1))
			if err != nil {
				return nil, err
			}
			key := entry.(*jsonx.Array).At(0)
			if number, ok := key.(jsonx.Number); ok {
				key = number.String()
			}
			object.Set(key.(string), value)
		}
		return object, nil
	},
}
