package sqldb

import (
	"regexp"
	"strconv"
	"strings"

	"modernc.org/libc"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	parameterLimit   = 250000
	overflowSlot     = sqlite3.SQLITE_MAX_VARIABLE_NUMBER
	overflowFunction = "floway_parameter"
)

// Logical slots include the gaps before numbered parameters. SQLite only
// needs physical slots for the parameters that occur in the statement.
type sparseParameters struct {
	count int
	slots map[int]int32
	names map[int]string
}

// Match SQLite's quoted text, comments, identifiers and Tcl-style parameters.
var parameterTokens = regexp.MustCompile(
	`(?s)'(?:''|[^'])*'|"(?:""|[^"])*"|\x60(?:\x60\x60|[^\x60])*\x60|\[[^\]]*\]` +
		`|--[^\n]*|/\*.*?(?:\*/|$)|[\w\x80-\x{10ffff}][\w$\x80-\x{10ffff}]*` +
		`|\?[0-9]*|[:@$#](?:::)*[\w$\x80-\x{10ffff}]+(?:[\w$\x80-\x{10ffff}]|::)*(?:\([^\s)]*\))?|\S`)

// SQLite uses the original expression text as the implicit column name.
// Preserve it in SQL so an enclosing SELECT resolves the same identifiers.
type resultList struct {
	start, end     int
	changed, alias bool
	last           string
}

func (r *resultList) finish(query string, compact *strings.Builder, copied *int) {
	if r.changed && !r.alias {
		compact.WriteString(query[*copied:r.end])
		compact.WriteString(` AS "`)
		compact.WriteString(strings.ReplaceAll(query[r.start:r.end], `"`, `""`))
		compact.WriteByte('"')
		*copied = r.end
	}
	*r = resultList{}
}

func (c *conn) prepareSparse(text uintptr) (*stmt, uintptr, error) {
	query := libc.GoString(text)
	params := &sparseParameters{slots: map[int]int32{}, names: map[int]string{}}
	named := map[string]int{}
	var compact strings.Builder
	lists := map[int]*resultList{}
	copied, depth := 0, 0
	for offset := 0; offset < len(query); {
		span := parameterTokens.FindStringIndex(query[offset:])
		if span == nil {
			break
		}
		start := offset + span[0]
		offset += span[1]
		token := query[start:offset]
		if strings.HasPrefix(token, "--") || strings.HasPrefix(token, "/*") {
			// SQLite includes a comment after the first token of an unaliased
			// result expression in its implicit column name.
			if r := lists[depth]; r != nil && r.start != 0 {
				r.end = offset
			}
			continue
		}
		keyword := strings.ToUpper(token)
		if r := lists[depth]; r != nil {
			switch keyword {
			case ",", ")", ";", "FROM", "WHERE", "GROUP", "HAVING", "ORDER", "LIMIT", "UNION", "INTERSECT", "EXCEPT", "WINDOW":
				r.finish(query, &compact, &copied)
				if token != "," {
					delete(lists, depth)
				}
			default:
				if r.end == 0 && (keyword == "DISTINCT" || keyword == "ALL") {
					continue
				}
				if r.end == 0 {
					r.start = start
				}
				if keyword == "AS" || r.changed && isAlias(r.last, token) {
					r.alias = true
				}
				r.end, r.last = offset, token
			}
		}
		switch keyword {
		case "SELECT", "RETURNING":
			lists[depth] = &resultList{}
		case "(":
			depth++
		case ")":
			depth--
			if r := lists[depth]; r != nil {
				r.end, r.last = offset, token
			}
		}
		if token == ";" && params.count > 0 {
			query = query[:offset]
			break
		}
		if !isParameter(token) {
			continue
		}
		for _, r := range lists {
			r.changed = true
		}
		index := params.count + 1
		switch token[0] {
		case '?':
			if len(token) > 1 {
				n, err := strconv.Atoi(token[1:])
				if err != nil || n < 1 || n > parameterLimit {
					return nil, 0, &Error{Code: sqlite3.SQLITE_ERROR, Message: "variable number must be between ?1 and ?250000"}
				}
				index = n
			}
		default:
			if existing, ok := named[token]; ok {
				index = existing
			} else {
				named[token] = index
				params.names[index] = token
			}
		}
		if index > parameterLimit {
			return nil, 0, &Error{Code: sqlite3.SQLITE_ERROR, Message: "too many SQL variables"}
		}
		params.count = max(params.count, index)
		slot := params.slots[index]
		first := slot == 0
		if first {
			slot = int32(len(params.slots) + 1)
			params.slots[index] = slot
		}
		compact.WriteString(query[copied:start])
		if slot >= overflowSlot {
			compact.WriteString(overflowFunction + "(?" + strconv.Itoa(overflowSlot) + ",")
			compact.WriteString(strconv.Itoa(int(slot) - overflowSlot))
			compact.WriteByte(')')
		} else {
			compact.WriteByte('?')
			if !first {
				compact.WriteString(strconv.Itoa(int(slot)))
			}
		}
		copied = offset
	}
	if r := lists[depth]; r != nil {
		r.finish(query, &compact, &copied)
	}
	compact.WriteString(query[copied:])
	if len(params.slots) >= overflowSlot && c.parameterType == 0 {
		if err := c.registerOverflow(); err != nil {
			return nil, 0, err
		}
	}
	sql, err := libc.CString(compact.String())
	if err != nil {
		return nil, 0, err
	}
	defer libc.Xfree(c.tls, sql)
	s, _, err := c.compile(sql)
	if err != nil {
		return nil, 0, err
	}
	s.sparse = params
	return s, text + uintptr(len(query)), nil
}

func isParameter(token string) bool {
	return token != "" && strings.ContainsRune("?:@$#", rune(token[0]))
}

func isAlias(previous, token string) bool {
	if previous == "" || previous != ")" && !isParameter(previous) && (previous[0] < '0' || previous[0] > '9') {
		return false
	}
	switch token[0] {
	case '"', '\'', '`', '[':
		return true
	}
	return (token[0] == '_' || token[0] >= 'A' && token[0] <= 'Z' || token[0] >= 'a' && token[0] <= 'z') && !strings.EqualFold(token, "COLLATE")
}
