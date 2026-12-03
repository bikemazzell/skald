package listen

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const deadman = 5 * time.Second

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	var zero T
	select {
	case v := <-ch:
		return v
	case <-time.After(deadman):
		t.Fatalf("timed out waiting for %s", what)
	}
	return zero
}

func deliver[T any](t *testing.T, ch chan<- T, v T, what string) {
	t.Helper()
	select {
	case ch <- v:
	case <-time.After(deadman):
		t.Fatalf("timed out delivering %s", what)
	}
}

type fakeSegmenter struct {
	mu      sync.Mutex
	buf     []float32
	ready   bool
	calls   []string
	flushes int
}

func (f *fakeSegmenter) Accept(frame []float32) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Accept")
	f.buf = append(f.buf, frame...)
	f.ready = len(frame) > 0 && frame[len(frame)-1] == -1
	return len(frame) > 0 && frame[0] != 0
}

func (f *fakeSegmenter) Flush() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Flush")
	f.flushes++
	f.ready = len(f.buf) > 0
}

func (f *fakeSegmenter) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Reset")
	f.buf, f.ready = nil, false
}

func (f *fakeSegmenter) Next() ([]float32, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.ready {
		return nil, false
	}
	s := f.buf
	f.buf, f.ready = nil, false
	return s, true
}

func (f *fakeSegmenter) flushCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.flushes
}

func (f *fakeSegmenter) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

type fakeRecognizer struct {
	calls atomic.Int32
	text  func(n int) string
}

func (r *fakeRecognizer) Transcribe(s []float32) (string, error) {
	r.calls.Add(1)
	if r.text != nil {
		return r.text(len(s)), nil
	}
	return fmt.Sprintf(" %d\n", len(s)), nil
}

type gatedRecognizer struct {
	calls   atomic.Int32
	decoded atomic.Bool
	gate    chan struct{}
	entered chan struct{}
}

func (r *gatedRecognizer) Transcribe(s []float32) (string, error) {
	if r.calls.Add(1) == 1 {
		close(r.entered)
	}
	<-r.gate
	r.decoded.Store(true)
	return fmt.Sprintf(" %d\n", len(s)), nil
}

type failingRecognizer struct {
	err   error
	calls atomic.Int32
}

func (r *failingRecognizer) Transcribe([]float32) (string, error) {
	r.calls.Add(1)
	return "", r.err
}

func tone(n int) []float32 {
	return slices.Repeat([]float32{1}, n)
}

func silence(n int) []float32 {
	return make([]float32, n)
}

func ended(f []float32) []float32 {
	f[len(f)-1] = -1
	return f
}

func tapEmits() (func(string) bool, <-chan string) {
	ch := make(chan string, 64)
	return func(text string) bool {
		ch <- text
		return true
	}, ch
}

func collected(emitted <-chan string) []string {
	var got []string
	for {
		select {
		case text := <-emitted:
			got = append(got, text)
		default:
			return got
		}
	}
}

func hookAbort(t *testing.T) <-chan struct{} {
	t.Helper()
	aborted := make(chan struct{}, 1)
	onAbort = func() { aborted <- struct{}{} }
	t.Cleanup(func() { onAbort = nil })
	return aborted
}

func start(ctx context.Context, frames <-chan []float32, wait func() error, seg Segmenter, rec Recognizer, emit func(string) bool) <-chan error {
	result := make(chan error, 1)
	go func() { result <- Run(ctx, frames, wait, seg, rec, emit) }()
	return result
}

var noWait = func() error { return nil }

func TestRunEmitsEachSegmentOnce(t *testing.T) {
	frames := make(chan []float32)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	for _, n := range []int{160, 320, 480} {
		deliver(t, frames, ended(tone(n)), "a segment")
	}
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := collected(emitted); !slices.Equal(got, []string{"160", "320", "480"}) {
		t.Errorf("emitted %q, want [160 320 480]", got)
	}
	if got := rec.calls.Load(); got != 3 {
		t.Errorf("recognizer called %d times, want 3", got)
	}
}

func TestRunFlushesTailOnClose(t *testing.T) {
	frames := make(chan []float32)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	emit, emitted := tapEmits()
	waited := false
	wait := func() error {
		waited = true
		return nil
	}
	result := start(context.Background(), frames, wait, seg, rec, emit)
	deliver(t, frames, tone(100), "an open segment")
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := collected(emitted); !slices.Equal(got, []string{"100"}) {
		t.Errorf("emitted %q, want [100]", got)
	}
	if seg.flushCount() != 1 || !waited {
		t.Errorf("Flush called %d times and wait called %v, want 1 and true", seg.flushCount(), waited)
	}
}

func TestRunFlushesTailOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	frames := make(chan []float32, 8)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	emit, emitted := tapEmits()
	result := start(ctx, frames, noWait, seg, rec, emit)
	for range 8 {
		frames <- tone(100)
	}
	cancel()
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil after cancel", err)
	}
	if got := collected(emitted); !slices.Equal(got, []string{"800"}) {
		t.Errorf("emitted %q, want [800] from the drained frames", got)
	}
	if seg.flushCount() != 1 {
		t.Errorf("Flush called %d times, want 1", seg.flushCount())
	}
}

func TestRunSkipsEmptyText(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &fakeRecognizer{text: func(int) string { return "  " }}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	deliver(t, frames, ended(tone(160)), "a segment")
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := collected(emitted); len(got) != 0 {
		t.Errorf("emitted %q, want nothing for blank text", got)
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1", got)
	}
}

func TestRunIntakeNotBlockedByDecode(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	deliver(t, frames, ended(tone(160)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	for _, n := range []int{320, 480, 640} {
		deliver(t, frames, ended(tone(n)), "a segment while a decode runs")
	}
	close(frames)
	close(rec.gate)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := collected(emitted); !slices.Equal(got, []string{"160", "320", "480", "640"}) {
		t.Errorf("emitted %q, want [160 320 480 640]", got)
	}
	if got := rec.calls.Load(); got != 4 {
		t.Errorf("recognizer called %d times, want 4", got)
	}
}

func TestRunEmitFalseDiscardsQueue(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	var emitted []string
	emit := func(text string) bool {
		emitted = append(emitted, text)
		return false
	}
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	deliver(t, frames, ended(tone(160)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	for _, n := range []int{320, 480} {
		deliver(t, frames, ended(tone(n)), "a queued segment")
	}
	close(frames)
	close(rec.gate)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if !slices.Equal(emitted, []string{"160"}) {
		t.Errorf("emitted %q, want [160] only", emitted)
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1", got)
	}
}

func TestRunEmitFalseEndsAtOnce(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	record, emitted := tapEmits()
	emit := func(text string) bool {
		record(text)
		return false
	}
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	deliver(t, frames, ended(tone(160)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	close(rec.gate)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil while frames stays open", err)
	}
	if got := collected(emitted); !slices.Equal(got, []string{"160"}) {
		t.Errorf("emitted %q, want [160] only", got)
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1", got)
	}
}

func TestRunQueueHolds60s(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	deliver(t, frames, ended(tone(512)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	for range 60 {
		deliver(t, frames, ended(tone(16000)), "a 1 s segment")
	}
	close(frames)
	close(rec.gate)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil with exactly 60 s queued", err)
	}
	if got := rec.calls.Load(); got != 61 {
		t.Errorf("recognizer called %d times, want 61", got)
	}
	if got := len(collected(emitted)); got != 61 {
		t.Errorf("emitted %d texts, want 61", got)
	}
}

func TestRunBacklogErrors(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	aborted := hookAbort(t)
	var emits atomic.Int32
	emit := func(string) bool {
		emits.Add(1)
		return true
	}
	stopped := false
	result := start(context.Background(), frames, func() error { stopped = true; return nil }, seg, rec, emit)
	deliver(t, frames, ended(tone(512)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	for range 61 {
		deliver(t, frames, ended(tone(16000)), "a 1 s segment")
	}
	await(t, aborted, "onAbort")
	if !stopped {
		t.Error("capture still running at backlog abort")
	}
	if rec.decoded.Load() {
		t.Error("the active decode ended before its gate opened")
	}
	select {
	case err := <-result:
		t.Fatalf("Run returned %v while a decode was running", err)
	default:
	}
	close(rec.gate)
	err := await(t, result, "Run")
	if !errors.Is(err, ErrBacklog) {
		t.Errorf("Run = %v, want ErrBacklog", err)
	}
	if !rec.decoded.Load() {
		t.Error("Run returned before the active decode ended")
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1", got)
	}
	if got := emits.Load(); got != 0 {
		t.Errorf("emitted %d texts, want 0 after the abort", got)
	}
}

func TestRunBacklogOnTailFlush(t *testing.T) {
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	aborted := hookAbort(t)
	var emits atomic.Int32
	emit := func(string) bool {
		emits.Add(1)
		return true
	}
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	deliver(t, frames, ended(tone(512)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	for range 60 {
		deliver(t, frames, ended(tone(16000)), "a 1 s segment")
	}
	deliver(t, frames, tone(16000), "the open tail")
	close(frames)
	await(t, aborted, "onAbort")
	close(rec.gate)
	if err := await(t, result, "Run"); !errors.Is(err, ErrBacklog) {
		t.Errorf("Run = %v, want ErrBacklog", err)
	}
	if got := rec.calls.Load(); got != 1 || emits.Load() != 0 {
		t.Errorf("recognizer called %d times and emitted %d texts, want 1 and 0", got, emits.Load())
	}
}

func TestRunBacklogDuringDrain(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	frames := make(chan []float32, 1)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	aborted := hookAbort(t)
	var emits atomic.Int32
	emit := func(string) bool {
		emits.Add(1)
		return true
	}
	result := start(ctx, frames, noWait, seg, rec, emit)
	frames <- ended(tone(512))
	await(t, rec.entered, "the first decode to start")
	speech := ended(tone(16000))
	for range 61 {
		deliver(t, frames, speech, "a 1 s segment")
	}
	cancel()
	await(t, aborted, "onAbort")
	close(rec.gate)
	if err := await(t, result, "Run"); !errors.Is(err, ErrBacklog) {
		t.Errorf("Run = %v, want ErrBacklog", err)
	}
	if got := rec.calls.Load(); got != 1 || emits.Load() != 0 {
		t.Errorf("recognizer called %d times and emitted %d texts, want 1 and 0", got, emits.Load())
	}
}

func TestRunCaptureErrorDiscards(t *testing.T) {
	errBoom := errors.New("boom")
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &gatedRecognizer{gate: make(chan struct{}), entered: make(chan struct{})}
	aborted := hookAbort(t)
	var emits atomic.Int32
	emit := func(string) bool {
		emits.Add(1)
		return true
	}
	wait := func() error { return errBoom }
	result := start(context.Background(), frames, wait, seg, rec, emit)
	deliver(t, frames, ended(tone(160)), "segment 1")
	await(t, rec.entered, "the first decode to start")
	deliver(t, frames, ended(tone(320)), "segment 2")
	close(frames)
	await(t, aborted, "onAbort")
	if rec.decoded.Load() {
		t.Error("the active decode ended before its gate opened")
	}
	select {
	case err := <-result:
		t.Fatalf("Run returned %v while a decode was running", err)
	default:
	}
	close(rec.gate)
	err := await(t, result, "Run")
	if !errors.Is(err, errBoom) {
		t.Errorf("Run = %v, want errBoom", err)
	}
	if !rec.decoded.Load() {
		t.Error("Run returned before the active decode ended")
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1: segment 2 must be discarded", got)
	}
	if got := emits.Load(); got != 0 {
		t.Errorf("emitted %d texts, want 0 after the abort", got)
	}
}

func TestRunAbortDuringEmitDiscards(t *testing.T) {
	errBoom := errors.New("boom")
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &fakeRecognizer{}
	aborted := hookAbort(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var emits atomic.Int32
	emit := func(string) bool {
		emits.Add(1)
		entered <- struct{}{}
		<-release
		return true
	}
	wait := func() error { return errBoom }
	result := start(context.Background(), frames, wait, seg, rec, emit)
	deliver(t, frames, ended(tone(160)), "segment 1")
	await(t, entered, "the first emit to start")
	deliver(t, frames, ended(tone(320)), "segment 2")
	close(frames)
	await(t, aborted, "onAbort")
	close(release)
	err := await(t, result, "Run")
	if !errors.Is(err, errBoom) {
		t.Errorf("Run = %v, want errBoom", err)
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1: segment 2 must be discarded", got)
	}
	if got := emits.Load(); got != 1 {
		t.Errorf("emit called %d times, want 1", got)
	}
}

func TestRunResetsFirst(t *testing.T) {
	frames := make(chan []float32)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	result := start(context.Background(), frames, noWait, seg, rec, func(string) bool { return true })
	deliver(t, frames, ended(tone(160)), "a segment")
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if log := seg.callLog(); len(log) == 0 || log[0] != "Reset" {
		t.Errorf("segmenter calls begin with %q, want Reset", log)
	}
}

func TestRunGuardFlushesAt28s(t *testing.T) {
	frames := make(chan []float32)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	speech := tone(16000)
	for range 28 {
		deliver(t, frames, speech, "1 s of speech")
	}
	deliver(t, frames, tone(1), "the sample past 28 s")
	if got := await(t, emitted, "the 28 s segment"); got != "448001" {
		t.Errorf("first emitted %q, want 448001", got)
	}
	if got := seg.flushCount(); got != 1 {
		t.Errorf("Flush called %d times past 28 s, want 1", got)
	}
	for range 28 {
		deliver(t, frames, speech, "1 s of speech after the restart")
	}
	deliver(t, frames, ended(silence(16000)), "the end of the segment")
	if got := await(t, emitted, "the second segment"); got != "464000" {
		t.Errorf("second emitted %q, want 464000", got)
	}
	if got := seg.flushCount(); got != 1 {
		t.Errorf("Flush called %d times at 28 s after the restart, want still 1", got)
	}
	for range 28 {
		deliver(t, frames, speech, "1 s of speech")
	}
	deliver(t, frames, tone(1), "the sample past 28 s")
	if got := await(t, emitted, "the third segment"); got != "448001" {
		t.Errorf("third emitted %q, want 448001", got)
	}
	if got := seg.flushCount(); got != 2 {
		t.Errorf("Flush called %d times, want 2", got)
	}
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := rec.calls.Load(); got != 3 {
		t.Errorf("recognizer called %d times, want 3", got)
	}
}

func TestRunGuardIgnoresSilence(t *testing.T) {
	frames := make(chan []float32)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	for range 27 {
		deliver(t, frames, silence(16000), "1 s of silence")
	}
	deliver(t, frames, silence(11200), "the last 0.7 s of silence")
	deliver(t, frames, tone(16000), "1 s of speech")
	deliver(t, frames, ended(silence(16000)), "the end of the segment")
	await(t, emitted, "the first segment")
	if got := seg.flushCount(); got != 0 {
		t.Errorf("Flush called %d times for 1 s of speech, want 0", got)
	}
	for range 20 {
		deliver(t, frames, tone(16000), "1 s of speech")
	}
	for range 10 {
		deliver(t, frames, silence(16000), "1 s of silence")
	}
	for range 9 {
		deliver(t, frames, tone(16000), "1 s of speech")
	}
	deliver(t, frames, ended(silence(16000)), "the end of the segment")
	await(t, emitted, "the second segment")
	if got := seg.flushCount(); got != 0 {
		t.Errorf("Flush called %d times for 20 s and 9 s of speech around silence, want 0", got)
	}
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := rec.calls.Load(); got != 2 {
		t.Errorf("recognizer called %d times, want 2", got)
	}
}

func TestRunGuardResetsOnSegment(t *testing.T) {
	frames := make(chan []float32)
	seg, rec := &fakeSegmenter{}, &fakeRecognizer{}
	emit, emitted := tapEmits()
	result := start(context.Background(), frames, noWait, seg, rec, emit)
	for range 2 {
		for range 20 {
			deliver(t, frames, tone(16000), "1 s of speech")
		}
		deliver(t, frames, ended(tone(16000)), "the end of the segment")
		if got := await(t, emitted, "a segment"); got != "336000" {
			t.Errorf("emitted %q, want 336000", got)
		}
	}
	if got := seg.flushCount(); got != 0 {
		t.Errorf("Flush called %d times, want 0: a returned segment restarts the count", got)
	}
	close(frames)
	if err := await(t, result, "Run"); err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := rec.calls.Load(); got != 2 {
		t.Errorf("recognizer called %d times, want 2", got)
	}
}

func TestRunReturnsRecognizerError(t *testing.T) {
	errRec := errors.New("model failed")
	frames := make(chan []float32)
	seg := &fakeSegmenter{}
	rec := &failingRecognizer{err: errRec}
	result := start(context.Background(), frames, noWait, seg, rec, func(string) bool { return true })
	deliver(t, frames, ended(tone(160)), "a segment")
	err := await(t, result, "Run")
	if !errors.Is(err, errRec) {
		t.Errorf("Run = %v, want an error that wraps the recognizer error", err)
	}
}

func TestRunRecognizerErrorStopsWorker(t *testing.T) {
	errRec := errors.New("model failed")
	frames := make(chan []float32, 3)
	seg := &fakeSegmenter{}
	rec := &failingRecognizer{err: errRec}
	result := start(context.Background(), frames, noWait, seg, rec, func(string) bool { return true })
	for _, n := range []int{160, 320, 480} {
		frames <- ended(tone(n))
	}
	close(frames)
	if err := await(t, result, "Run"); !errors.Is(err, errRec) {
		t.Errorf("Run = %v, want the recognizer error", err)
	}
	if got := rec.calls.Load(); got != 1 {
		t.Errorf("recognizer called %d times, want 1: the error ends the session", got)
	}
}

func TestJoin(t *testing.T) {
	for _, c := range []struct{ text, phrase, want string }{
		{"", "a", "a"},
		{"a", "b", "a b"},
		{"a\n", "b", "a\nb"},
		{"a\u00a0", "b", "a\u00a0b"},
		{"a\u3000", "b", "a\u3000b"},
	} {
		if got := Join(c.text, c.phrase); got != c.want {
			t.Errorf("Join(%q, %q) = %q, want %q", c.text, c.phrase, got, c.want)
		}
	}
}

func TestRunCancelWaitsForCaptureTail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	frames := make(chan []float32, 1)
	emit, emitted := tapEmits()
	waited := false
	wait := func() error {
		if !waited {
			frames <- tone(100)
			close(frames)
			waited = true
		}
		return nil
	}
	err := Run(ctx, frames, wait, &fakeSegmenter{}, &fakeRecognizer{}, emit)
	if err != nil {
		t.Fatal(err)
	}
	if got := collected(emitted); !slices.Equal(got, []string{"100"}) {
		t.Fatalf("tail = %q, want [100] after capture completes", got)
	}
}

func TestRunCancelReturnsCaptureFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	boom := errors.New("capture failed")
	err := Run(ctx, make(chan []float32), func() error { return boom }, &fakeSegmenter{}, &fakeRecognizer{}, func(string) bool { return true })
	if !errors.Is(err, boom) {
		t.Fatalf("Run = %v, want capture failure", err)
	}
}
