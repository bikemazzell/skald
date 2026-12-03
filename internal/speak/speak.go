// Package speak synthesizes sentences ahead of playback.
package speak

import (
	"context"
	"strings"
)

// Sentences splits text at periods, exclamation marks, question marks, and newlines.
func Sentences(text string) []string {
	var sentences []string
	start := 0
	for index, character := range text {
		end := index + 1
		switch character {
		case '.', '!', '?':
		case '\n':
			end = index
		default:
			continue
		}
		if sentence := strings.TrimSpace(text[start:end]); sentence != "" {
			sentences = append(sentences, sentence)
		}
		start = index + 1
	}
	if sentence := strings.TrimSpace(text[start:]); sentence != "" {
		sentences = append(sentences, sentence)
	}
	return sentences
}

type SayFunc func(text, lang string) ([]float32, int, error)

type PlayFunc func(ctx context.Context, samples []float32, rate int) error

// Run plays sentences in order while synthesizing ahead. It waits for any
// active synthesis to finish before returning, including after cancellation.
func Run(ctx context.Context, text, lang string, say SayFunc, play PlayFunc) error {
	ctx, cancel := context.WithCancel(ctx)
	type audio struct {
		samples []float32
		rate    int
		err     error
	}
	ready := make(chan audio, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(ready)
		for _, sentence := range Sentences(text) {
			if ctx.Err() != nil {
				return
			}
			samples, rate, err := say(sentence, lang)
			select {
			case ready <- audio{samples, rate, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		cancel()
		<-done
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case next, ok := <-ready:
			if !ok || ctx.Err() != nil {
				return nil
			}
			if next.err != nil {
				return next.err
			}
			if err := play(ctx, next.samples, next.rate); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
	}
}
