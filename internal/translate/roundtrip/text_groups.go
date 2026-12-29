package roundtrip

import (
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
	"github.com/XiaoMengXinX/Floway-Go/internal/translate/shared"
)

// Clients may merge or split adjacent text parts. The parts of a turn are
// therefore grouped into channels, whose joined text is what digests cover and
// references refer to.

// ChannelText is the text that a part adds to a channel.
type ChannelText struct {
	Channel string
	Field   string      // the member of the part that holds the text
	Text    jsonx.Value // original value of the field
}

// ChannelFunc returns the text of a part; ok is false if it has none.
type ChannelFunc func(part *jsonx.Object) (text ChannelText, ok bool)

// TextGroup is a channel with the parts that make it up.
type TextGroup struct {
	Channel string
	Text    string
	Fields  []GroupedField
}

// GroupedField is the position of a part in its channel.
type GroupedField struct {
	Part   *jsonx.Object
	Field  string
	Offset int // in UTF-16 code units
}

// GroupTexts groups parts whose projected values are already strings.
func GroupTexts(parts *jsonx.Array, project ChannelFunc) []TextGroup {
	groups, _ := GroupWireTexts(parts, project)
	return groups
}

// GroupWireTexts concatenates wire values for digests and field placements,
// in the order of each channel's first occurrence.
func GroupWireTexts(parts *jsonx.Array, project ChannelFunc) ([]TextGroup, error) {
	groups := make([]TextGroup, 0)
	for _, channel := range collectChannels(parts, project) {
		group := TextGroup{Channel: channel.name}
		texts := make([]string, len(channel.parts))
		offset := 0
		for i, part := range channel.parts {
			text, err := common.ToString(part.text.Text)
			if err != nil {
				return nil, err
			}
			texts[i] = text
			group.Fields = append(group.Fields, GroupedField{part.part, part.text.Field, offset})
			offset += jsonx.UTF16Len(texts[i])
		}
		group.Text = jsonx.Concat(texts...)
		groups = append(groups, group)
	}
	return groups, nil
}

// ChannelContent is a channel with its joined text.
type ChannelContent struct {
	Channel string
	Text    jsonx.Value // a string or LazyText
}

// GroupTextValues groups parts whose projected values are strings or LazyText.
func GroupTextValues(parts *jsonx.Array, project ChannelFunc) []ChannelContent {
	contents, _ := GroupWireTextValues(parts, project)
	return contents
}

// GroupWireTextValues joins replay candidates, preserving LazyText and treating
// null and missing values as empty strings.
func GroupWireTextValues(parts *jsonx.Array, project ChannelFunc) ([]ChannelContent, error) {
	contents := make([]ChannelContent, 0)
	for _, channel := range collectChannels(parts, project) {
		texts := make([]jsonx.Value, len(channel.parts))
		for i, part := range channel.parts {
			texts[i] = part.text.Text
		}
		text, err := shared.JoinText(texts...)
		if err != nil {
			return nil, err
		}
		contents = append(contents, ChannelContent{channel.name, text})
	}
	return contents, nil
}

type channel struct {
	name  string
	parts []channelPart
}

type channelPart struct {
	part *jsonx.Object
	text ChannelText
}

func collectChannels(parts *jsonx.Array, project ChannelFunc) []*channel {
	var channels []*channel
	byName := map[string]*channel{}
	for _, item := range parts.All() {
		part, _ := item.(*jsonx.Object)
		text, ok := project(part)
		if !ok {
			continue
		}
		if byName[text.Channel] == nil {
			byName[text.Channel] = &channel{name: text.Channel}
			channels = append(channels, byName[text.Channel])
		}
		byName[text.Channel].parts = append(byName[text.Channel].parts, channelPart{part, text})
	}
	return channels
}

// TextPlacements says where the text fields of a turn are in their channels, by
// part and member.
type TextPlacements map[*jsonx.Object]map[string]TextPlacement

// Add records the positions of the parts in groups.
func (p TextPlacements) Add(groups []TextGroup) {
	for _, group := range groups {
		for _, field := range group.Fields {
			if p[field.Part] == nil {
				p[field.Part] = map[string]TextPlacement{}
			}
			p[field.Part][field.Field] = TextPlacement{group.Text, field.Offset}
		}
	}
}
