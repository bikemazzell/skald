package sherpa

import (
	"context"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bikemazzell/skald/internal/listen"
	"github.com/bikemazzell/skald/internal/models"
)

const (
	frameSize = 512
	deadman   = 5 * time.Second
	maxQuiet  = 30 * 16000 / 1000
)

func testVAD(t *testing.T) *VAD {
	t.Helper()
	dir := models.Dir("", os.Getenv)
	requireModels(t, dir, "stt")
	vad, err := NewVAD(dir)
	if err != nil {
		t.Fatalf("NewVAD(%q) = %v", dir, err)
	}
	t.Cleanup(vad.Close)
	return vad
}

func pull(vad *VAD) (segments [][]float32) {
	for s, ok := vad.Next(); ok; s, ok = vad.Next() {
		segments = append(segments, s)
	}
	return segments
}

func feedAll(vad *VAD, samples []float32) (segments [][]float32) {
	for chunk := range slices.Chunk(samples, frameSize) {
		vad.Accept(chunk)
		segments = append(segments, pull(vad)...)
	}
	vad.Flush()
	return append(segments, pull(vad)...)
}

func seconds(samples int) float64 { return float64(samples) / 16000 }

func counts(segments [][]float32) []int {
	c := make([]int, len(segments))
	for i, s := range segments {
		c[i] = len(s)
	}
	return c
}

func secondsEach(counts []int) []float64 {
	d := make([]float64, len(counts))
	for i, n := range counts {
		d[i] = seconds(n)
	}
	return d
}

func speech(t *testing.T, order []string) (samples []float32, ref string) {
	t.Helper()
	var refs []string
	for _, lang := range order {
		s, text := fixture(t, lang)
		samples = append(samples, s...)
		refs = append(refs, text)
	}
	return samples, strings.Join(refs, " ")
}

func TestNewVADMissingFile(t *testing.T) {
	const name = "silero_vad.onnx"
	_, err := NewVAD(sttDirWithout(t, name))
	if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "skald fetch stt") {
		t.Fatalf("NewVAD without %s = %v, want an error that names the file and says \"skald fetch stt\"", name, err)
	}
}

func TestNewVADEmptyModel(t *testing.T) {
	_, err := NewVAD(emptySTTDir(t, ""))
	if err == nil || !strings.Contains(err.Error(), "cannot load the vad model") {
		t.Fatalf("NewVAD over an empty model file = %v, want an error that says \"cannot load the vad model\"", err)
	}
}

func TestVADCloseTwice(t *testing.T) {
	vad := testVAD(t)
	vad.Close()
	vad.Close()
}

func TestVADSplitsTwoPhrases(t *testing.T) {
	vad := testVAD(t)
	en, _ := fixture(t, "en")
	de, _ := fixture(t, "de")
	got := feedAll(vad, slices.Concat(en, make([]float32, 16000), de))
	if len(got) != 2 {
		t.Fatalf("got %d segments of %v s, want 2", len(got), secondsEach(counts(got)))
	}
}

func TestVADIgnoresSilence(t *testing.T) {
	vad := testVAD(t)
	for zeros := range slices.Chunk(make([]float32, 3*16000), frameSize) {
		if vad.Accept(zeros) {
			t.Fatal("Accept reported speech for zeros")
		}
	}
	vad.Flush()
	if got := pull(vad); len(got) != 0 {
		t.Fatalf("Next gave %d segments for 3 s of zeros, want 0", len(got))
	}
}

func audible(samples []float32) (n int) {
	for _, s := range samples {
		if math.Abs(float64(s)) >= 0.01 {
			n++
		}
	}
	return n
}

// Next returns samples without their position, so each segment is located in the input by its content.
func keptAudible(t *testing.T, input []float32, segments [][]float32) int {
	t.Helper()
	total, from := 0, 0
	for i, s := range segments {
		start := from
		for start+len(s) <= len(input) && !slices.Equal(input[start:start+len(s)], s) {
			start++
		}
		if start+len(s) > len(input) {
			t.Fatalf("segment %d is not a part of the input", i+1)
		}
		total += audible(input[start : start+len(s)])
		from = start + len(s)
	}
	return total
}

func TestVADLongSpeechKeepsWords(t *testing.T) {
	order := []string{"en", "de", "sl", "en", "de", "sl", "en", "en"}
	input, ref := speech(t, order)
	segments := feedAll(testVAD(t), input)
	rec := testRecognizer(t, 4)
	var texts []string
	for _, s := range segments {
		text, err := rec.Transcribe(s)
		if err != nil {
			t.Fatalf("Transcribe of a %.2f s segment = %v", seconds(len(s)), err)
		}
		texts = append(texts, text)
	}
	hyp := strings.Join(texts, " ")
	kept, total := keptAudible(t, input, segments), audible(input)
	percent := 100 * float64(kept) / float64(total)
	t.Logf("input %.2f s from %d fixtures; %d segments of %v s; %d of %d audible samples kept (%.1f%%); WER %.3f", seconds(len(input)), len(order), len(segments), secondsEach(counts(segments)), kept, total, percent, wer(ref, hyp))
	t.Logf("hypothesis: %s", hyp)
	if kept*10 < total*9 {
		t.Errorf("the segments keep %d of %d audible samples (%.1f%%), want 90%% or more", kept, total, percent)
	}
	if got := wer(ref, hyp); got > 0.15 {
		t.Errorf("the transcript has WER %.3f, want 0.15 or less\nreference: %s", got, ref)
	}
}

func squeeze(samples []float32) []float32 {
	var out, run []float32
	keep := func() {
		if len(run) <= maxQuiet {
			out = append(out, run...)
		}
		run = run[:0]
	}
	for _, s := range samples {
		if math.Abs(float64(s)) < 0.01 {
			run = append(run, s)
			continue
		}
		keep()
		out = append(out, s)
	}
	keep()
	return out
}

type guardSpy struct {
	listen.Segmenter
	flushed chan struct{}
	mu      sync.Mutex
	flushes []int
	lengths []int
}

func (s *guardSpy) Flush() {
	s.mu.Lock()
	s.flushes = append(s.flushes, len(s.lengths))
	s.mu.Unlock()
	select {
	case s.flushed <- struct{}{}:
	default:
	}
	s.Segmenter.Flush()
}

func (s *guardSpy) Next() ([]float32, bool) {
	samples, ok := s.Segmenter.Next()
	if ok {
		s.mu.Lock()
		s.lengths = append(s.lengths, len(samples))
		s.mu.Unlock()
	}
	return samples, ok
}

type fakeRecognizer struct{ calls atomic.Int32 }

func (r *fakeRecognizer) Transcribe([]float32) (string, error) {
	r.calls.Add(1)
	return "", nil
}

func deliver(t *testing.T, frames chan<- []float32, rest []float32) []float32 {
	t.Helper()
	n := min(frameSize, len(rest))
	select {
	case frames <- rest[:n]:
	case <-time.After(deadman):
		t.Fatal("timed out delivering a frame")
	}
	return rest[n:]
}

func await(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(deadman):
		t.Fatal("timed out waiting for Run")
	}
	return nil
}

func TestVADSustainedSpeechBounded(t *testing.T) {
	order := slices.Repeat([]string{"en", "de", "sl"}, 9)
	input, _ := speech(t, order)
	input = squeeze(input)
	spy := &guardSpy{Segmenter: testVAD(t), flushed: make(chan struct{}, 16)}
	rec := &fakeRecognizer{}
	frames := make(chan []float32)
	result := make(chan error, 1)
	go func() {
		result <- listen.Run(context.Background(), frames, func() error { return nil }, spy, rec, func(string) bool { return true })
	}()

	rest, guarded := input, false
	for len(rest) > 0 && !guarded {
		rest = deliver(t, frames, rest)
		select {
		case <-spy.flushed:
			guarded = true
		default:
		}
	}
	guardAt := len(input) - len(rest)
	if !guarded {
		t.Fatalf("no Flush after %.1f s of squeezed speech with the input still open: the input still has pauses (make it denser) or the 28 s guard did not fire", seconds(guardAt))
	}
	for len(rest) > 0 {
		rest = deliver(t, frames, rest)
	}
	close(frames)
	if err := await(t, result); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}

	spy.mu.Lock()
	flushes, lens := slices.Clone(spy.flushes), slices.Clone(spy.lengths)
	spy.mu.Unlock()
	if between := flushes[len(flushes)-1] - flushes[0] - 1; between < 1 {
		t.Fatalf("the guard Flush at %.1f s gave its own segment and %.1f s more speech gave %d more: the VAD stopped working after a Flush", seconds(guardAt), seconds(len(input)-guardAt), between)
	}
	kept := 0
	for _, n := range lens {
		kept += n
		if n > 30*16000 {
			t.Errorf("a segment has %.2f s, want 30 s or less", seconds(n))
		}
	}
	t.Logf("input %.1f s squeezed from %d fixtures; guard Flush at %.1f s; %d Flush calls at segment counts %v; %d segments of %v s; %d samples kept (%.1f%%)", seconds(len(input)), len(order), seconds(guardAt), len(flushes), flushes, len(lens), secondsEach(lens), kept, 100*float64(kept)/float64(len(input)))
	if got := rec.calls.Load(); got != int32(len(lens)) {
		t.Errorf("the recognizer decoded %d segments, want %d: each segment exactly once", got, len(lens))
	}
	if kept*10 < len(input)*9 {
		t.Errorf("the segments keep %d of %d samples (%.1f%%), want 90%% or more", kept, len(input), 100*float64(kept)/float64(len(input)))
	}
}
