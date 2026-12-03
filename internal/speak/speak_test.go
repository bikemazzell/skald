package speak

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestSentences(t *testing.T) {
	for _, test := range []struct {
		text string
		want []string
	}{
		{"Hi. How are you?\nFine", []string{"Hi.", "How are you?", "Fine"}},
		{"   ", nil},
		{"\n  ¡Hola!\r\n\n  Ciao.  ", []string{"¡Hola!", "Ciao."}},
	} {
		if got := Sentences(test.text); !slices.Equal(got, test.want) {
			t.Errorf("Sentences(%q) = %q, want %q", test.text, got, test.want)
		}
	}
}

func TestRunPlaysInOrder(t *testing.T) {
	var played []float32
	say := func(text, lang string) ([]float32, int, error) {
		if lang != "en" {
			return nil, 0, errors.New("wrong language")
		}
		switch text {
		case "One.":
			return []float32{1}, 16000, nil
		case "Two?":
			return []float32{2}, 16000, nil
		case "Three!":
			return []float32{3}, 16000, nil
		default:
			return nil, 0, errors.New("unexpected sentence")
		}
	}
	play := func(_ context.Context, samples []float32, rate int) error {
		if rate != 16000 {
			return errors.New("wrong sample rate")
		}
		played = append(played, samples...)
		return nil
	}
	if err := Run(t.Context(), "One. Two? Three!", "en", say, play); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(played, []float32{1, 2, 3}) {
		t.Errorf("played %v, want [1 2 3]", played)
	}
}

func TestRunPipelines(t *testing.T) {
	secondStarted := make(chan struct{})
	say := func(text, _ string) ([]float32, int, error) {
		if text == "Two." {
			close(secondStarted)
		}
		return nil, 16000, nil
	}
	play := func(context.Context, []float32, int) error {
		select {
		case <-secondStarted:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("second synthesis did not start during playback")
		}
	}
	if err := Run(t.Context(), "One. Two.", "en", say, play); err != nil {
		t.Fatal(err)
	}
}

func TestRunCancelStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	say := func(string, string) ([]float32, int, error) {
		return nil, 16000, nil
	}
	var calls int
	play := func(ctx context.Context, _ []float32, _ int) error {
		calls++
		cancel()
		return ctx.Err()
	}
	if err := Run(ctx, "One. Two. Three.", "en", say, play); err != nil {
		t.Fatalf("Run after cancel = %v, want nil", err)
	}
	if calls != 1 {
		t.Errorf("play called %d times, want 1", calls)
	}
}

func TestRunWaitsForSay(t *testing.T) {
	playErr := errors.New("speaker failed")
	for _, test := range []struct {
		name string
		want error
	}{
		{"cancel", nil},
		{"play error", playErr},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sayStarted := make(chan struct{})
			releaseSay := make(chan struct{})
			defer func() {
				if releaseSay != nil {
					close(releaseSay)
				}
			}()
			playStarted := make(chan struct{})
			playStopped := make(chan struct{})
			var sayDone atomic.Bool
			sayGate := releaseSay
			say := func(text, _ string) ([]float32, int, error) {
				if text == "Two." {
					close(sayStarted)
					<-sayGate
					sayDone.Store(true)
				}
				return nil, 16000, nil
			}
			play := func(ctx context.Context, _ []float32, _ int) error {
				defer close(playStopped)
				close(playStarted)
				if test.want != nil {
					<-sayStarted
					return test.want
				}
				<-ctx.Done()
				return ctx.Err()
			}
			type result struct {
				err     error
				sayDone bool
			}
			returned := make(chan result, 1)
			go func() {
				err := Run(ctx, "One. Two.", "en", say, play)
				returned <- result{err, sayDone.Load()}
			}()
			for _, started := range []<-chan struct{}{playStarted, sayStarted} {
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("playback and synthesis did not start")
				}
			}
			if test.want == nil {
				cancel()
			}
			select {
			case <-playStopped:
			case <-time.After(5 * time.Second):
				t.Fatal("playback did not stop while synthesis was blocked")
			}
			select {
			case <-returned:
				t.Fatal("Run returned while synthesis was blocked")
			case <-time.After(20 * time.Millisecond):
			}
			close(releaseSay)
			releaseSay = nil
			select {
			case got := <-returned:
				if !got.sayDone || !errors.Is(got.err, test.want) {
					t.Errorf("Run returned %v with sayDone=%t, want %v after synthesis", got.err, got.sayDone, test.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Run did not return after synthesis finished")
			}
		})
	}
}

func TestRunSayErrorReturns(t *testing.T) {
	want := errors.New("synthesis failed")
	say := func(string, string) ([]float32, int, error) {
		return nil, 0, want
	}
	play := func(context.Context, []float32, int) error {
		t.Error("played failed synthesis")
		return nil
	}
	if err := Run(t.Context(), "One. Two.", "en", say, play); !errors.Is(err, want) {
		t.Errorf("Run = %v, want %v", err, want)
	}
}
