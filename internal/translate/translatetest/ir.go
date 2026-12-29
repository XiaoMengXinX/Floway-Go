// Package translatetest converts between the Go types of the translation
// packages and the form that their golden vectors use. It also holds stand-ins
// for the blob store and the sidecar codec. It is imported by tests only.
package translatetest

import (
	"fmt"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/ir"
)

func integer(object *jsonx.Object, key string) int {
	number, _ := object.Number(key)
	return int(number.Float64())
}

func number(i int) jsonx.Value { return jsonx.Int(int64(i)) }

// Objects converts a JSON array of objects. It returns nil for anything else.
func Objects(value any) []*jsonx.Object {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil
	}
	objects := make([]*jsonx.Object, array.Len())
	for i, item := range array.All() {
		objects[i], _ = item.(*jsonx.Object)
	}
	return objects
}

// ObjectsValue is the inverse of [Objects], and jsonx.Undefined for nil.
func ObjectsValue(objects []*jsonx.Object) any {
	if objects == nil {
		return jsonx.Undefined
	}
	array := jsonx.NewArray()
	for _, object := range objects {
		array.Append(object)
	}
	return array
}

// Header converts a request header.
func Header(value any) ir.Header {
	object, _ := value.(*jsonx.Object)
	settings, _ := object.Object("settings")
	choice, present := object.Get("tool_choice")
	return ir.Header{Settings: settings, Tools: Objects(object.Field("tools")), ToolChoice: choice, ToolChoiceNull: present && choice == nil}
}

// HeaderValue is the inverse of [Header].
func HeaderValue(header ir.Header) any {
	value := jsonx.NewObject(jsonx.M("settings", header.Settings), jsonx.M("tools", ObjectsValue(header.Tools)))
	if header.ToolChoice != nil || header.ToolChoiceNull {
		value.Set("tool_choice", header.ToolChoice)
	}
	return value
}

// Turns converts a list of turns, which may include restored ones.
func Turns(value any) []ir.Turn {
	array, _ := value.(*jsonx.Array)
	turns := make([]ir.Turn, 0, array.Len())
	for _, item := range array.All() {
		object := item.(*jsonx.Object)
		kind, _ := object.String("kind")
		turn := ir.Turn{Kind: ir.TurnKind(kind)}
		if turn.Kind == ir.RestoredTurn {
			ids, _ := object.Array("sourceCallIds")
			turn.Restored = &ir.Restored{Turn: object.Field("turn"), SourceCallIDs: ids.Items()}
		} else {
			turn.Items = Objects(object.Field("items"))
		}
		turns = append(turns, turn)
	}
	return turns
}

// TurnsValue is the inverse of [Turns].
func TurnsValue(turns []ir.Turn) any {
	array := jsonx.NewArray()
	for _, turn := range turns {
		value := jsonx.NewObject(jsonx.M("kind", string(turn.Kind)))
		if turn.Kind == ir.RestoredTurn {
			value.Set("turn", turn.Restored.Turn)
			value.Set("sourceCallIds", jsonx.NewArray(turn.Restored.SourceCallIDs...))
		} else {
			value.Set("items", ObjectsValue(append([]*jsonx.Object{}, turn.Items...)))
		}
		array.Append(value)
	}
	return array
}

// Path converts a path.
func Path(value any) ir.Path {
	array, _ := value.(*jsonx.Array)
	path := make(ir.Path, 0, array.Len())
	for _, element := range array.All() {
		// A fraction cannot be the index of an element and stays what it is.
		if index, ok := jsonx.ReadSafeInteger(element); ok {
			element = int(index)
		}
		path = append(path, element)
	}
	return path
}

// PathValue is the inverse of [Path].
func PathValue(path ir.Path) any {
	array := jsonx.NewArray()
	for _, element := range path {
		if index, ok := element.(int); ok {
			element = number(index)
		}
		array.Append(element)
	}
	return array
}

// FragmentIDs converts a list of fragment IDs, or returns nil if there is none.
func FragmentIDs(value any) []int {
	array, ok := value.(*jsonx.Array)
	if !ok {
		return nil
	}
	ids := make([]int, 0, array.Len())
	for _, id := range array.All() {
		ids = append(ids, int(id.(jsonx.Number).Float64()))
	}
	return ids
}

// FragmentIDsValue is the inverse of [FragmentIDs].
func FragmentIDsValue(ids []int) any {
	if ids == nil {
		return jsonx.Undefined
	}
	array := jsonx.NewArray()
	for _, id := range ids {
		array.Append(number(id))
	}
	return array
}

// Record converts a record of an output IR stream.
func Record(value any) ir.Record {
	object := value.(*jsonx.Object)
	choice, item := integer(object, "choice"), integer(object, "item")
	status, _ := object.String("status")
	switch kind, _ := object.String("type"); kind {
	case "write":
		kind, _ := object.String("kind")
		return ir.Write{
			Kind: ir.WriteKind(kind), Path: Path(object.Field("path")), Value: object.Field("value"),
			FragmentIDs: FragmentIDs(object.Field("referencePieceIds")),
		}
	case "start":
		start := ir.Start{}
		if id, ok := object.String("id"); ok {
			start.ID = &id
		}
		if created, ok := jsonx.ReadSafeInteger(object.Field("created")); ok {
			start.Created = &created
		}
		return start
	case "part_end":
		return ir.PartEnd{Choice: choice, Item: item, Part: integer(object, "part")}
	case "item_end":
		return ir.ItemEnd{Choice: choice, Item: item, Status: ir.Status(status)}
	case "choice_end":
		reason, _ := object.String("finish_reason")
		return ir.ChoiceEnd{Choice: choice, FinishReason: ir.FinishReason(reason)}
	case "finish":
		return ir.Finish{Status: ir.Status(status)}
	case "error":
		failure, _ := object.Object("error")
		return ir.Failure{Error: failure}
	case "ping":
		return ir.Ping{}
	default:
		panic(fmt.Sprintf("unknown record type %q", kind))
	}
}

// RecordValue is the inverse of [Record].
func RecordValue(record ir.Record) any {
	value := jsonx.NewObject()
	set := func(key string, item any) { value.Set(key, item) }
	switch record := record.(type) {
	case ir.Write:
		set("type", "write")
		set("kind", string(record.Kind))
		set("path", PathValue(record.Path))
		set("value", record.Value)
		set("referencePieceIds", FragmentIDsValue(record.FragmentIDs))
	case ir.Start:
		set("type", "start")
		if record.ID != nil {
			set("id", *record.ID)
		}
		if record.Created != nil {
			set("created", jsonx.Int(*record.Created))
		}
	case ir.PartEnd:
		set("type", "part_end")
		set("choice", number(record.Choice))
		set("item", number(record.Item))
		set("part", number(record.Part))
	case ir.ItemEnd:
		set("type", "item_end")
		set("choice", number(record.Choice))
		set("item", number(record.Item))
		if record.Status != "" {
			set("status", string(record.Status))
		}
	case ir.ChoiceEnd:
		set("type", "choice_end")
		set("choice", number(record.Choice))
		set("finish_reason", string(record.FinishReason))
	case ir.Finish:
		set("type", "finish")
		set("status", string(record.Status))
	case ir.Failure:
		set("type", "error")
		set("error", record.Error)
	case ir.Ping:
		set("type", "ping")
	}
	return value
}

// RecordsValue converts a list of records.
func RecordsValue(records []ir.Record) any {
	array := jsonx.NewArray()
	for _, record := range records {
		array.Append(RecordValue(record))
	}
	return array
}

// StringSet converts a decoded $set or an array of strings.
func StringSet(value any) map[string]bool {
	var items []any
	switch value := value.(type) {
	case *testvec.Set:
		items = value.Items
	case *jsonx.Array:
		items = value.Items()
	default:
		return nil
	}
	set := map[string]bool{}
	for _, item := range items {
		set[item.(string)] = true
	}
	return set
}
