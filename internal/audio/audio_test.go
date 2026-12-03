package audio

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gen2brain/malgo"
)

const deadman = 5 * time.Second

func await[T any](t *testing.T, ch <-chan T, what string) (T, bool) {
	t.Helper()
	var zero T
	select {
	case v, ok := <-ch:
		return v, ok
	case <-time.After(deadman):
		t.Fatalf("timed out waiting for %s", what)
	}
	return zero, false
}

func play(ctx context.Context, samples []float32, rate int) <-chan error {
	result := make(chan error, 1)
	go func() { result <- Play(ctx, samples, rate, malgo.BackendNull) }()
	return result
}

func drain(t *testing.T, frames <-chan []float32) {
	t.Helper()
	for {
		frame, ok := await(t, frames, "the frames channel to close")
		if !ok {
			return
		}
		if len(frame) == 0 {
			t.Error("captured an empty frame")
		}
	}
}

func TestCaptureDeliversAndCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames, wait, err := Capture(ctx, malgo.BackendNull)
	if err != nil {
		t.Fatal(err)
	}
	frame, ok := await(t, frames, "the first frame")
	if !ok {
		t.Fatal("the frames channel closed before a frame arrived")
	}
	if len(frame) != 160 {
		t.Errorf("the first frame has %d samples, want 160: 10 ms at 16 kHz", len(frame))
	}
	cancel()
	drain(t, frames)
	if err := wait(); err != nil {
		t.Errorf("wait = %v, want nil after cancel", err)
	}
}

func TestCaptureOverflowErrors(t *testing.T) {
	frames, wait, err := capture(context.Background(), 2, malgo.BackendNull)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- wait() }()
	if err, _ := await(t, result, "wait"); !errors.Is(err, ErrOverflow) {
		t.Errorf("wait = %v, want ErrOverflow", err)
	}
	if held := len(frames); held != 2 {
		t.Errorf("the channel held %d frames, want 2: it must fill before the overflow", held)
	}
	for range 2 {
		if frame, ok := <-frames; !ok || len(frame) == 0 {
			t.Fatalf("a buffered frame is missing or empty after wait returned: ok %v, %d samples", ok, len(frame))
		}
	}
	if _, ok := <-frames; ok {
		t.Error("the channel is still open after wait returned")
	}
}

func TestPlayReturns(t *testing.T) {
	start := time.Now()
	err, _ := await(t, play(context.Background(), slices.Repeat([]float32{0.5}, 3200), 16000), "Play")
	if err != nil {
		t.Fatalf("Play = %v, want nil", err)
	}
	if took := time.Since(start); took < 100*time.Millisecond {
		t.Errorf("Play returned after %v, want at least 100 ms", took)
	}
}

func TestPlayCancel(t *testing.T) {
	// Cancel after 50 ms: by then the device has served about five 10 ms periods.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(50*time.Millisecond, cancel)
	err, _ := await(t, play(ctx, make([]float32, 160000), 16000), "Play")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Play = %v, want context.Canceled", err)
	}
}

func TestBadBackendErrors(t *testing.T) {
	bad := malgo.Backend(99)
	frames, wait, err := Capture(context.Background(), bad)
	if err == nil || frames != nil || wait != nil {
		t.Fatalf("Capture on an unknown backend returned frames %v, wait %v, err %v; want nil, nil, an error", frames, wait != nil, err)
	}
	if err := Play(context.Background(), make([]float32, 160), 16000, bad); err == nil {
		t.Error("Play on an unknown backend returned nil, want an error")
	}
}
