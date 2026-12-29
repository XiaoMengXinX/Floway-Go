package jsregexp

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustCompile(t *testing.T, pattern, flags string) *RegExp {
	t.Helper()
	re, err := Compile(pattern, flags)
	if err != nil {
		t.Fatal(err)
	}
	return re
}

func TestCancellationInterruptsBacktracking(t *testing.T) {
	re := mustCompile(t, `^(a+)+$`, "")
	subject := strings.Repeat("a", 40) + "é" // not ASCII, so the matcher runs it
	cause := errors.New("client went away")
	before := runtime.NumGoroutine()

	ctx, cancel := context.WithCancelCause(context.Background())
	time.AfterFunc(20*time.Millisecond, func() { cancel(cause) })
	start := time.Now()
	if _, err := re.Test(ctx, subject); err != cause {
		t.Fatalf("Test error = %v, want %v", err, cause)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("interrupted after %v", elapsed)
	}
	if _, err := re.Exec(ctx, "a", 0); err != cause {
		t.Errorf("Exec with a cancelled context: %v", err)
	}
	if matched, err := re.Test(ctx, "a"); re.linear == nil || matched || err != cause {
		t.Errorf("linear Test with a cancelled context = %v, %v", matched, err)
	}
	if matched, err := re.Test(context.Background(), "aé"); matched || err != nil {
		t.Errorf("Test after an interrupt = %v, %v", matched, err)
	}
	for deadline := time.Now().Add(5 * time.Second); runtime.NumGoroutine() > before; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d goroutines, %d before", runtime.NumGoroutine(), before)
		}
	}
}

func TestConcurrentUse(t *testing.T) {
	re := mustCompile(t, `(?<year>\d{4})-(\d\d)`, "g")
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			for j := range 20 {
				year := fmt.Sprint(1000 + 100*i + j)
				m, err := re.Exec(ctx, "é "+year+"-12", 0)
				if err != nil || m == nil {
					t.Errorf("Exec = %v, %v", m, err)
					return
				}
				if got, _ := m.Named("year"); got != year || m.Groups[0].Start != 2 {
					t.Errorf("year = %q at %d, want %q", got, m.Groups[0].Start, year)
				}
			}
		})
	}
	wg.Wait()
}

func TestBacktrackingMemoryIsBounded(t *testing.T) {
	re := mustCompile(t, `^(?:a|b)*c`, "")
	_, err := re.Test(context.Background(), strings.Repeat("a", 20_000_000)+"é")
	if err != ErrStackOverflow {
		t.Fatalf("error = %v, want %v", err, ErrStackOverflow)
	}
	if ok, err := re.Test(context.Background(), "abcé"); !ok || err != nil {
		t.Errorf("Test after an overflow = %v, %v", ok, err)
	}
}

// Compile decides whether a pattern is acceptable for all later calls.
func TestLimits(t *testing.T) {
	nested := func(open, close string, levels int) string {
		return strings.Repeat(open, levels) + "a" + strings.Repeat(close, levels)
	}
	for name, pattern := range map[string]string{
		"groups":              strings.Repeat("()", maxCaptures) + "a",
		"nested groups":       nested("(", ")", 6000),
		"nested non-captures": nested("(?:", ")", 200_000),
		"nested alternatives": nested("(?:x|", ")", 4000),
		"nested lookaheads":   nested("(?=", ")", 6000),
		"nested options":      nested("(?:", ")?", 3800),
	} {
		re, err := Compile(pattern, "")
		if err != nil {
			t.Errorf("%s: %.60v", name, err)
			continue
		}
		for _, subject := range []string{"a", "aé"} {
			if ok, err := re.Test(t.Context(), subject); !ok || err != nil {
				t.Errorf("%s: Test(%q) = %v, %v", name, subject, ok, err)
			}
			if m, err := re.Exec(t.Context(), subject, 0); m == nil || err != nil {
				t.Errorf("%s: Exec(%q) = %v, %v", name, subject, m, err)
			}
		}
	}
	for reason, pattern := range map[string]string{
		tooManyCaptures: strings.Repeat("()", maxCaptures+1),
		tooLarge:        nested("(?=", ")", maxDepth),
	} {
		var syntaxError *SyntaxError
		if _, err := Compile(pattern, ""); !errors.As(err, &syntaxError) || !strings.HasSuffix(err.Error(), ": "+reason) {
			t.Errorf("%s: %.60v", reason, err)
		}
	}
}

func TestInactiveCapturesOfAlternatives(t *testing.T) {
	for _, tc := range []struct {
		index int
		want  []captureRange
	}{
		{2, []captureRange{{1, 10}}},
		{3, []captureRange{{1, 2}, {4, 10}}},
	} {
		s := groupState{captureIndex: tc.index, inactive: []captureRange{{1, 2}}}
		for captures := 4; captures <= 10; captures += 2 {
			s.newAlternative(captures)
		}
		if !slices.Equal(s.inactive, tc.want) {
			t.Errorf("index %d: inactive = %v, want %v", tc.index, s.inactive, tc.want)
		}
	}
}

func TestHighCaptureReference(t *testing.T) {
	for _, n := range []int{254, 255, 256} {
		pattern := "^" + strings.Repeat("()", n-1) + fmt.Sprintf(`(?<last>a)\%d\k<last>$`, n)
		re := mustCompile(t, pattern, "u")
		m, err := re.Exec(t.Context(), "aaa", 0)
		if err != nil || m == nil || len(m.Groups) != n+1 || m.Groups[n] != (Group{Name: "last", Matched: true, Text: "a", End: 1}) {
			t.Errorf("%d captures: missing or incorrect last group, error = %v", n, err)
		}
		if ok, err := re.Test(t.Context(), "aa"); ok || err != nil {
			t.Errorf("%d captures: Test(aa) = %v, %v", n, ok, err)
		}
	}
}

func TestQuantityBounds(t *testing.T) {
	for _, quantity := range []string{"2147483648", "4294967296", strings.Repeat("9", 60)} {
		pattern := "a{" + quantity + ",2147483646}"
		checkEntry(t, corpusEntry{pattern: pattern, err: "Invalid regular expression: /" + pattern + "/: numbers out of order in {} quantifier"})
		checkEntry(t, corpusEntry{pattern: "a{" + quantity + ",2147483647}", matches: []corpusMatch{{subject: "aa"}}})
		checkEntry(t, corpusEntry{pattern: "a{1," + quantity + "}", matches: []corpusMatch{{subject: "aa", matched: true, offsets: []int{0, 2}}}})
	}
}

func TestLinearPatterns(t *testing.T) {
	for _, c := range []struct {
		pattern, flags string
		linear         bool
	}{
		{`^(?:gpt|claude)-[\w.-]+$`, "", true},
		{`a{2,3}?|[^\s\]-]\b`, "", true},
		{`a{01,02}|(?<n>é)|[]|\ca`, "", true},
		{`(?i:ſ)\p{Lu}`, "iu", true},
		{`[[a-z]--\q{k|ab}]`, "v", true},
		{`(a)\1`, "", false},
		{`(?=a)`, "", false},
		{`(?<!a)`, "", false},
		{`^a`, "m", false},
		{`a{2000}`, "", false},
	} {
		if got := mustCompile(t, c.pattern, c.flags).linear != nil; got != c.linear {
			t.Errorf("/%s/%s linear = %v, want %v", c.pattern, c.flags, got, c.linear)
		}
	}
}

func BenchmarkCompile(b *testing.B) {
	for b.Loop() {
		if _, err := Compile(`^claude-(opus|sonnet)-.+$`, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkTest(b *testing.B) {
	for name, subject := range map[string]string{"linear": "claude-sonnet-4", "matcher": "claude-sonnet-é"} {
		b.Run(name, func(b *testing.B) {
			re, err := Compile(`^claude-(opus|sonnet)-.+$`, "")
			if err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				re.Test(context.Background(), subject)
			}
		})
	}
}
