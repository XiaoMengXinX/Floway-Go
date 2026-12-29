package jsregexp

import (
	"context"
	"errors"
	"unicode/utf16"
)

// ErrStackOverflow reports that a match needs more memory for backtracking than
// is available. JavaScript throws a RangeError with this message, though not for
// exactly the same lengths of the string.
var ErrStackOverflow = errors.New(stackOverflow)

const (
	// maxFrames bounds the backtracking state to 256 MiB. V8 stops at 64 MiB,
	// but its entries are smaller.
	maxFrames = 256 << 20 / 8
	// pollInterval is the number of steps between checks of the context and of
	// maxFrames.
	pollInterval = 1 << 14
)

// frame is an entry of the backtracking stack. If target is not negative,
// matching resumes there with value as the position. Otherwise the register
// ^target gets back its former value.
type frame struct{ target, value int32 }

// matcher runs a program on a string. It explores the same alternatives in the
// same order as V8.
type matcher struct {
	*program
	ctx       context.Context
	input     []uint16
	registers []int32
	stack     []frame
	steps     int // left until the next poll
}

// match returns the start and end of each group of the first match, -1 for a
// group that has not matched, or nil. It searches from start on, or tries only
// start if sticky.
func (p *program) match(ctx context.Context, input []uint16, start int, sticky bool) ([]int32, error) {
	var stack [64]frame
	m := &matcher{program: p, ctx: ctx, input: input, stack: stack[:0], steps: pollInterval}
	m.registers = make([]int32, p.registers)
	for i := range m.registers[:2*p.captureCount] {
		m.registers[i] = -1
	}
	last := len(input)
	if sticky || p.startOnly {
		last = start
	}
	for ; start <= last; start++ {
		end, err := m.run(start)
		if err != nil {
			return nil, err
		}
		if end >= 0 {
			groups := m.registers[:2*p.captureCount]
			groups[0], groups[1] = int32(start), int32(end)
			return groups, nil
		}
	}
	return nil, nil
}

func (m *matcher) push(target, value int32) {
	m.stack = append(m.stack, frame{target, value})
}

func (m *matcher) set(register, value int32) {
	m.push(^register, m.registers[register])
	m.registers[register] = value
}

func (m *matcher) poll() error {
	m.steps = pollInterval
	if m.ctx.Err() != nil {
		return context.Cause(m.ctx)
	}
	if len(m.stack) > maxFrames {
		return ErrStackOverflow
	}
	return nil
}

// run returns the end of the match that starts at pos, or -1.
func (m *matcher) run(pos int) (end int, err error) {
	pc := 0
	for {
		if m.steps--; m.steps < 0 {
			if err := m.poll(); err != nil {
				return -1, err
			}
		}
		in := &m.code[pc]
		ok := true
		switch in.op {
		case opFail:
			ok = false
		case opMatch:
			return pos, nil
		case opJump:
			pc = int(in.target)
			continue
		case opSplit:
			next, other := int32(pc+1), in.target
			if in.lazy {
				next, other = other, next
			}
			m.push(other, int32(pos))
			pc = int(next)
			continue
		case opUnit:
			if in.backward {
				pos--
				ok = pos >= 0 && m.input[pos] == in.unit
				break
			}
			ok = pos < len(m.input) && m.input[pos] == in.unit
			pos++
		case opSet:
			if in.backward {
				pos--
				ok = pos >= 0 && in.set.contains(rune(m.input[pos]))
				break
			}
			ok = pos < len(m.input) && in.set.contains(rune(m.input[pos]))
			pos++
		case opCodePointSet:
			var c rune
			if in.backward {
				c, pos = m.readBackward(pos)
			} else {
				c, pos = m.readForward(pos)
			}
			ok = c >= 0 && in.set.contains(c)
		case opRun:
			pos, ok = m.runGreedily(in, pc, pos)
			pc++ // past opRunRetry
		case opRunRetry:
			// The frame below holds the position after the minimum.
			lowest := int(m.stack[len(m.stack)-1].value)
			pos--
			if in.unicode && pos > lowest && m.insidePair(pos) {
				pos--
			}
			if pos > lowest {
				m.push(int32(pc), int32(pos))
			} else {
				m.stack = m.stack[:len(m.stack)-1]
			}
		case opSetRegister:
			m.set(in.register, int32(pos))
		case opClear:
			m.steps -= int(in.target - in.register)
			for r := in.register; r < in.target; r++ {
				if m.registers[r] != -1 {
					m.set(r, -1)
				}
			}
		case opResetCounter:
			m.set(in.counter, 0)
		case opLoop:
			body, exit := int32(pc+1), in.target
			if in.counter != noRegister {
				if count := m.registers[in.counter]; count < in.min {
					pc = int(body)
					continue
				} else if count >= in.max {
					pc = int(exit)
					continue
				}
			}
			if in.lazy {
				body, exit = exit, body
			}
			m.push(exit, int32(pos))
			pc = int(body)
			continue
		case opEndIteration:
			count := in.min
			if in.counter != noRegister {
				count = m.registers[in.counter]
			}
			// Beyond the minimum, an iteration must not be empty.
			if in.register != noRegister && count >= in.min && m.registers[in.register] == int32(pos) {
				ok = false
				break
			}
			if in.counter != noRegister {
				m.set(in.counter, count+1)
			}
			pc = int(in.target)
			continue
		case opLookaround:
			m.registers[in.register] = int32(len(m.stack))
			m.registers[in.register+1] = int32(pos)
			if in.negative {
				m.push(in.target, int32(pos))
			}
		case opLookaroundEnd:
			height := int(m.registers[in.register])
			if in.negative {
				m.unwind(height)
				ok = false
				break
			}
			m.commit(height)
			pos = int(m.registers[in.register+1])
		case opReference:
			pos, ok = m.matchReference(in, pos)
		case opTextStart:
			ok = pos == 0
		case opTextEnd:
			ok = pos == len(m.input)
		case opLineStart:
			ok = pos == 0 || isLineTerminator(m.input[pos-1])
		case opLineEnd:
			ok = pos == len(m.input) || isLineTerminator(m.input[pos])
		case opWordBoundary, opNotWordBoundary:
			before := pos > 0 && in.set.contains(rune(m.input[pos-1]))
			after := pos < len(m.input) && in.set.contains(rune(m.input[pos]))
			ok = (before != after) == (in.op == opWordBoundary)
		}
		if ok {
			pc++
			continue
		}
		if pc, pos = m.backtrack(); pc < 0 {
			return -1, nil
		}
	}
}

// backtrack restores registers up to the last choice and returns where to go on
// from there, or -1 if none is left.
func (m *matcher) backtrack() (pc, pos int) {
	for i := len(m.stack) - 1; i >= 0; i-- {
		f := m.stack[i]
		if f.target >= 0 {
			m.stack = m.stack[:i]
			return int(f.target), int(f.value)
		}
		m.registers[^f.target] = f.value
	}
	m.stack = m.stack[:0]
	return -1, 0
}

// unwind restores the registers changed since the stack had the given height and
// gives up the choices.
func (m *matcher) unwind(height int) {
	for i := len(m.stack) - 1; i >= height; i-- {
		if f := m.stack[i]; f.target < 0 {
			m.registers[^f.target] = f.value
		}
	}
	m.stack = m.stack[:height]
}

// commit gives up the choices made since the stack had the given height. The
// former values of capture groups stay, for backtracking to before that.
func (m *matcher) commit(height int) {
	kept := m.stack[:height]
	for _, f := range m.stack[height:] {
		if f.target < 0 && int(^f.target) < 2*m.captureCount {
			kept = append(kept, f)
		}
	}
	m.stack = kept
}

// runGreedily matches opRun and pushes the choice of fewer characters.
func (m *matcher) runGreedily(in *instruction, pc, pos int) (end int, ok bool) {
	lowest, count := pos, int32(0)
	previous := pos
	for ; count < in.max; count++ {
		var c rune
		next := pos + 1
		if in.unicode {
			c, next = m.readForward(pos)
		} else if pos < len(m.input) {
			c = rune(m.input[pos])
		} else {
			c = -1
		}
		if c < 0 || !in.set.contains(c) {
			break
		}
		if count < in.min {
			lowest = next
		}
		previous, pos = pos, next
	}
	m.steps -= int(count)
	switch {
	case count < in.min:
		return 0, false
	case count == in.min:
	case count == in.min+1:
		m.push(int32(pc+2), int32(previous))
	default:
		m.push(0, int32(lowest)) // read by opRunRetry, never resumed
		m.push(int32(pc+1), int32(pos))
	}
	return pos, true
}

// insidePair reports whether pos separates the halves of a surrogate pair.
func (m *matcher) insidePair(pos int) bool {
	return pos > 0 && pos < len(m.input) && isTrail(rune(m.input[pos])) && isLead(rune(m.input[pos-1]))
}

// readForward returns the code point at pos and the position after it. It
// returns -1 at the end and between the halves of a surrogate pair.
func (m *matcher) readForward(pos int) (rune, int) {
	if pos >= len(m.input) {
		return -1, pos
	}
	c := rune(m.input[pos])
	switch {
	case isLead(c) && m.insidePair(pos+1):
		return utf16.DecodeRune(c, rune(m.input[pos+1])), pos + 2
	case isTrail(c) && m.insidePair(pos):
		return -1, pos
	}
	return c, pos + 1
}

// readBackward is readForward for the code point that ends at pos.
func (m *matcher) readBackward(pos int) (rune, int) {
	if pos == 0 {
		return -1, pos
	}
	c := rune(m.input[pos-1])
	switch {
	case isTrail(c) && m.insidePair(pos-1):
		return utf16.DecodeRune(rune(m.input[pos-2]), c), pos - 2
	case isLead(c) && m.insidePair(pos):
		return -1, pos
	}
	return c, pos - 1
}

// matchReference matches the text of a capture group again.
func (m *matcher) matchReference(in *instruction, pos int) (end int, ok bool) {
	// Both are set or neither is: a group contains no reference to itself.
	start, stop := int(m.registers[in.register]), int(m.registers[in.register+1])
	if start >= 0 {
		length := stop - start
		m.steps -= length
		from, to := pos, pos+length
		if in.backward {
			from, to = pos-length, pos
		}
		if from < 0 || to > len(m.input) || !m.equal(in, m.input[start:stop], m.input[from:to]) {
			return 0, false
		}
		pos += to - from
		if in.backward {
			pos = from
		}
	}
	if in.unicode && m.insidePair(pos) {
		return 0, false
	}
	return pos, true
}

func (m *matcher) equal(in *instruction, a, b []uint16) bool {
	for i := 0; i < len(a); i++ {
		if a[i] == b[i] {
			continue
		}
		if !in.ignoreCase {
			return false
		}
		c, d := rune(a[i]), rune(b[i])
		if in.unicode {
			// Only the halves after differing leads need the lead.
			if isLead(c) && isLead(d) && i+1 < len(a) && isTrail(rune(a[i+1])) && isTrail(rune(b[i+1])) {
				i++
				c, d = utf16.DecodeRune(c, rune(a[i])), utf16.DecodeRune(d, rune(b[i]))
			} else if i > 0 && a[i-1] == b[i-1] && isLead(rune(a[i-1])) && isTrail(c) && isTrail(d) {
				lead := rune(a[i-1])
				c, d = utf16.DecodeRune(lead, c), utf16.DecodeRune(lead, d)
			}
		}
		if foldCase(c, in.unicode) != foldCase(d, in.unicode) {
			return false
		}
	}
	return true
}

func isLineTerminator(unit uint16) bool {
	return unit == '\n' || unit == '\r' || unit == 0x2028 || unit == 0x2029
}
