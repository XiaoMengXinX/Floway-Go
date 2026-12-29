package chatgpt

import (
	"maps"
	"strconv"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

type OutputRestorer struct {
	indices  map[any]int64
	ids      map[int64]any
	done     map[int64]any
	doneKeys []int64
}

func NewOutputRestorer() *OutputRestorer {
	return &OutputRestorer{indices: map[any]int64{}, ids: map[int64]any{}, done: map[int64]any{}}
}

func itemProperty(v any, key string) (any, error) {
	o, err := common.ReadableObject(v, key)
	if err != nil {
		return nil, err
	}
	if o == nil {
		return j.Undefined, nil
	}
	return o.Field(key), nil
}

func (r *OutputRestorer) Restore(event *j.Object) (*j.Object, error) {
	switch event.Field("type") {
	case "response.output_item.added", "response.output_item.done":
		index, err := j.RequireNonNegativeSafeInteger(event.Field("output_index"), "ChatGPT output_index")
		if err != nil {
			return nil, err
		}
		item, err := common.ReadableObject(event.Field("item"), "id")
		if err != nil {
			return nil, err
		}
		if id := first(item.Field("id")); id != nil {
			if prev, ok := r.indices[id]; ok && prev != index {
				return nil, j.TypeErrorf("ChatGPT output item %s has conflicting output_index values %d and %d", common.StringOf(id), prev, index)
			}
			if prev, ok := r.ids[index]; ok && prev != id {
				return nil, j.TypeErrorf("ChatGPT output_index %d has conflicting item IDs %s and %s", index, common.StringOf(prev), common.StringOf(id))
			}
			r.indices[id] = index
			r.ids[index] = id
		}
		if event.Field("type") == "response.output_item.done" {
			if _, exists := r.done[index]; !exists {
				r.doneKeys = append(r.doneKeys, index)
			}
			r.done[index] = event.Field("item")
		}
	case "response.completed", "response.incomplete", "response.failed":
		response, err := common.ReadableObject(event.Field("response"), "output")
		if err != nil {
			return nil, err
		}
		outputValue := any(j.Undefined)
		if response != nil {
			outputValue = response.Field("output")
		}
		missing, err := r.missing(outputValue)
		if err != nil {
			return nil, err
		}
		if !missing {
			return event, nil
		}
		merged := maps.Clone(r.done)
		seen := map[int64]bool{}
		err = iterateStated(outputValue, func(v any) error {
			id, err := itemProperty(v, "id")
			if err != nil {
				return err
			}
			id = first(id)
			index, ok := r.indices[id]
			if !ok {
				label := id
				if label == nil || label == j.Undefined {
					label, err = itemProperty(v, "type")
					if err != nil {
						return err
					}
				}
				return j.TypeErrorf("ChatGPT terminal output item %s has no observed output_index; cannot restore omitted output", common.StringOf(label))
			}
			if seen[index] {
				return j.TypeErrorf("ChatGPT terminal output repeats output_index %d", index)
			}
			seen[index] = true
			item, ok := v.(*j.Object)
			if !ok {
				return j.TypeErrorf("ChatGPT terminal output item %s has no observed output_index; cannot restore omitted output", common.StringOf(j.Undefined))
			}
			merged[index] = item
			return nil
		})
		if err != nil {
			return nil, err
		}
		result := j.NewArray()
		for i := range int64(len(merged)) {
			item, ok := merged[i]
			if !ok {
				return nil, j.TypeErrorf("ChatGPT terminal output is missing output_index %d", i)
			}
			result.Append(item)
		}
		response = response.ShallowCopy()
		response.Set("output", result)
		event = event.ShallowCopy()
		event.Set("response", response)
	}
	return event, nil
}

func (r *OutputRestorer) missing(stated any) (bool, error) {
	if len(r.doneKeys) == 0 {
		return false, nil
	}
	for _, i := range r.doneKeys {
		item, _ := r.done[i].(*j.Object)
		if id := first(item.Field("id")); id != nil {
			items, ok := stated.(*j.Array)
			if !ok {
				switch stated {
				case j.Undefined:
					return false, j.TypeErrorf("Cannot read properties of undefined (reading 'some')")
				case nil:
					return false, j.TypeErrorf("Cannot read properties of null (reading 'some')")
				}
				return false, j.TypeErrorf("stated.some is not a function")
			}
			found := false
			for _, v := range items.All() {
				statedID, err := itemProperty(v, "id")
				if err != nil {
					return false, err
				}
				if statedID == id {
					found = true
					break
				}
			}
			if !found {
				return true, nil
			}
			continue
		}
		current, err := statedIndex(stated, int(i))
		if err != nil {
			return false, err
		}
		var currentID, currentType any = j.Undefined, j.Undefined
		if current != nil && current != j.Undefined {
			currentID, err = itemProperty(current, "id")
			if err != nil {
				return false, err
			}
			currentType, err = itemProperty(current, "type")
			if err != nil {
				return false, err
			}
		}
		currentID = first(currentID)
		if currentID != nil || currentType != item.Field("type") {
			return true, nil
		}
	}
	return false, nil
}

func statedIndex(stated any, index int) (any, error) {
	property := strconv.Itoa(index)
	if stated == j.Undefined {
		return nil, j.TypeErrorf("Cannot read properties of undefined (reading '%s')", property)
	}
	switch stated := stated.(type) {
	case nil:
		return nil, j.TypeErrorf("Cannot read properties of null (reading '%s')", property)
	case *j.Array:
		if index < 0 || index >= stated.Len() {
			return j.Undefined, nil
		}
		return stated.At(index), nil
	case string:
		units := j.UTF16Units(stated)
		if index < 0 || index >= len(units) {
			return j.Undefined, nil
		}
		return j.FromUTF16(units[index : index+1]), nil
	case *j.Object:
		if value, ok := stated.Get(property); ok {
			return value, nil
		}
		return j.Undefined, nil
	}
	return j.Undefined, nil
}

func iterateStated(stated any, visit func(any) error) error {
	switch stated := stated.(type) {
	case *j.Array:
		for _, v := range stated.All() {
			if err := visit(v); err != nil {
				return err
			}
		}
		return nil
	case string:
		for _, unit := range j.UTF16Units(stated) {
			if err := visit(j.FromUTF16([]uint16{unit})); err != nil {
				return err
			}
		}
		return nil
	}
	return j.TypeErrorf("stated is not iterable")
}
