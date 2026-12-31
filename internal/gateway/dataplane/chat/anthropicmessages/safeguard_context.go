package anthropicmessages

import (
	"context"
	"strings"

	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	protocol "github.com/XiaoMengXinX/Floway-Go/internal/protocols/common"
)

const (
	truncatedSuffix = " [truncated]"
	middleMarker    = " [middle truncated] "
	omittedLine     = `{"meta":"earlier turns omitted"}`
	lineLimit       = 2000
	historyLimit    = 24000
)

type safeguardContext struct {
	environment, history string
}

func historyPrefix(s string) string {
	if j.UTF16Len(s) <= lineLimit {
		return s
	}
	return j.Slice(s, 0, lineLimit) + truncatedSuffix
}

func environmentContext(item *j.Object) string {
	env := child(item, "classifier_context")
	if env == nil {
		return "{}"
	}
	if git := child(env, "git_state"); git != nil {
		selected := j.NewObject()
		for _, key := range []string{"cwd", "root", "branch", "default_branch", "visibility"} {
			if value, ok := git.Get(key); ok {
				selected.Set(key, value)
			}
		}
		env = with(env, "git_state", selected)
	}
	text := protocol.JSONText(env)
	if j.UTF16Len(text) > 16000 {
		return j.Slice(text, 0, 16000-len(truncatedSuffix)) + truncatedSuffix
	}
	return text
}

type historyLine struct {
	text        string
	cost        int
	first, user bool
}

func historyText(ctx context.Context, v any, store j.BlobStore, user bool) (string, error) {
	if j.IsLazyText(v) {
		s, err := j.ReadLazyTextPrefix(ctx, v, store, lineLimit+1)
		return historyPrefix(s), err
	}
	s, _ := v.(string)
	if n := j.UTF16Len(s); user && n > lineLimit {
		half := lineLimit / 2
		return j.Slice(s, 0, half) + middleMarker + j.Slice(s, n-half, n), nil
	}
	return historyPrefix(s), nil
}

func summarizeHistory(ctx context.Context, messages *j.Array, store j.BlobStore) (string, error) {
	var lines []historyLine
	total := 0
	for i, v := range messages.Items() {
		msg := object(v)
		role := str(msg, "role")
		content := msg.Field("content")
		blocks := array(content).Items()
		if role == "user" && array(content) == nil {
			blocks = []any{j.NewObject(j.M("type", "text"), j.M("text", content))}
		}
		for _, b := range blocks {
			block := object(b)
			kind := str(block, "type")
			var entry *j.Object
			user := false
			switch {
			case role == "user" && kind == "text":
				text, err := historyText(ctx, block.Field("text"), store, true)
				if err != nil {
					return "", err
				}
				trimmed := j.Trim(text)
				if trimmed == "" {
					continue
				}
				user = !strings.HasPrefix(trimmed, "<system-reminder>")
				entry = j.NewObject(j.M("user", text))
			case role == "assistant" && kind == "compaction":
				text, err := historyText(ctx, block.Field("content"), store, false)
				if err != nil {
					return "", err
				}
				if j.Trim(text) == "" {
					continue
				}
				entry = j.NewObject(j.M("conversation_summary", text))
			case role == "assistant" && kind == "tool_use":
				input, _ := block.Get("input")
				if raw := protocol.JSONText(input); j.UTF16Len(raw) > lineLimit {
					input = j.Slice(raw, 0, lineLimit) + truncatedSuffix
				}
				entry = j.NewObject(j.M("assistant_tool_call", j.NewObject(j.M("name", block.Field("name")), j.M("input", input))))
			default:
				continue
			}
			text := protocol.JSONText(entry)
			cost := j.UTF16Len(text) + 1
			lines = append(lines, historyLine{text, cost, i == 0, user})
			total += cost
		}
	}
	return selectHistory(lines, total), nil
}

func selectHistory(lines []historyLine, total int) string {
	keep := make([]bool, len(lines))
	if total > historyLimit {
		firstEnd := 0
		for firstEnd < len(lines) && lines[firstEnd].first {
			firstEnd++
		}
		remaining := historyLimit - len(omittedLine) - 1
		firstBudget := historyLimit / 2
		for i := firstEnd - 1; i >= 0; i-- {
			if lines[i].cost > firstBudget {
				break
			}
			keep[i] = true
			firstBudget -= lines[i].cost
			remaining -= lines[i].cost
		}
		userBudget := remaining / 2
		for i := len(lines) - 1; i >= firstEnd; i-- {
			if lines[i].user && lines[i].cost <= userBudget {
				keep[i] = true
				userBudget -= lines[i].cost
				remaining -= lines[i].cost
			}
		}
		for i := len(lines) - 1; i >= firstEnd; i-- {
			if keep[i] {
				continue
			}
			if lines[i].cost > remaining {
				break
			}
			remaining -= lines[i].cost
			keep[i] = true
		}
	}
	var out []string
	omitted := false
	for i, line := range lines {
		if total > historyLimit && !keep[i] {
			omitted = true
			continue
		}
		if omitted && !line.first {
			out = append(out, omittedLine)
			omitted = false
		}
		out = append(out, line.text)
	}
	if omitted {
		out = append(out, omittedLine)
	}
	return strings.Join(out, "\n")
}
