package sherpa

import (
	"os"
	"slices"
	"testing"
	"time"
)

const (
	benchSamples = 5 * 16000
	benchThreads = 8 // TODO share the default of -threads with cmd/skald
	decodeBudget = 300 * time.Millisecond
)

func benchClip(t testing.TB) []float32 {
	t.Helper()
	samples, _ := fixture(t, "en")
	return slices.Repeat(samples, benchSamples/len(samples)+1)[:benchSamples]
}

func millis(times []time.Duration) []int64 {
	ms := make([]int64, len(times))
	for i, d := range times {
		ms[i] = d.Milliseconds()
	}
	return ms
}

func TestDecodeLatencyBudget(t *testing.T) {
	if os.Getenv("SKALD_BENCH") != "1" {
		t.Skip("set SKALD_BENCH=1 to measure the decode time (make bench)")
	}
	clip := benchClip(t)
	rec := testRecognizer(t, benchThreads)
	if text, err := rec.Transcribe(clip); err != nil || text == "" {
		t.Fatalf("warm-up Transcribe = %q, %v, want text", text, err)
	}
	times := make([]time.Duration, 5)
	for i := range times {
		start := time.Now()
		if _, err := rec.Transcribe(clip); err != nil {
			t.Fatalf("Transcribe = %v", err)
		}
		times[i] = time.Since(start)
	}
	median := slices.Sorted(slices.Values(times))[len(times)/2]
	ms := millis(times)
	t.Logf("decode of a 5 s clip with %d threads took %v ms, median %d ms, budget %d ms", benchThreads, ms, median.Milliseconds(), decodeBudget.Milliseconds())
	if median > decodeBudget {
		t.Errorf("decode of a 5 s clip with %d threads took %v ms, median %d ms, want %d ms or less", benchThreads, ms, median.Milliseconds(), decodeBudget.Milliseconds())
	}
}

func BenchmarkDecode5s(b *testing.B) {
	clip := benchClip(b)
	rec := testRecognizer(b, benchThreads)
	for b.Loop() {
		if _, err := rec.Transcribe(clip); err != nil {
			b.Fatal(err)
		}
	}
}
