package sherpa

import (
	"math"
	"strings"
	"testing"
	"unicode"
)

func words(text string) []string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return strings.Fields(b.String())
}

func wer(ref, hyp string) float64 {
	r, h := words(ref), words(hyp)
	if len(r) == 0 {
		if len(h) == 0 {
			return 0
		}
		return math.Inf(1)
	}
	prev := make([]int, len(h)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(r); i++ {
		cur := []int{i}
		for j := 1; j <= len(h); j++ {
			sub := prev[j-1]
			if r[i-1] != h[j-1] {
				sub++
			}
			cur = append(cur, min(prev[j]+1, cur[j-1]+1, sub))
		}
		prev = cur
	}
	return float64(prev[len(h)]) / float64(len(r))
}

func TestWER(t *testing.T) {
	for _, c := range []struct {
		ref, hyp string
		want     float64
	}{
		{"a b c", "a b c", 0},
		{"a b c", "a x c", 1.0 / 3},
		{"a b c", "a b", 1.0 / 3},
		{"a b c", "a b c d", 1.0 / 3},
		{"A, B. C", "a b c", 0},
		{"It's fine.", "its fine", 0},
		{"Danes je v Ljubljani lep in sončen dan.", "danes je v ljubljani lep in soncen dan", 1.0 / 8},
		{"a b c", "", 1},
		{"", "", 0},
		{"", "a", math.Inf(1)},
	} {
		if got := wer(c.ref, c.hyp); got != c.want {
			t.Errorf("wer(%q, %q) = %v, want %v", c.ref, c.hyp, got, c.want)
		}
	}
}
