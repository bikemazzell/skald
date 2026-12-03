package listen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

type Recognizer interface {
	Transcribe(samples []float32) (string, error)
}

type Segmenter interface {
	Accept(frame []float32) (speech bool)
	Flush()
	Reset()
	Next() ([]float32, bool)
}

var ErrBacklog = errors.New("listen: decode backlog")
var onAbort func()

const guardSamples = 448_000
const queueSamples = 960_000

type queue struct {
	mu      sync.Mutex
	cond    *sync.Cond
	pending [][]float32
	samples int
	end     bool
	drop    bool
	err     error
	done    chan struct{}
}

func (q *queue) push(s []float32) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.samples+len(s) > queueSamples {
		q.drop = true
		q.cond.Signal()
		return false
	}
	q.pending = append(q.pending, s)
	q.samples += len(s)
	q.cond.Signal()
	return true
}

func (q *queue) finish(drop bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.end, q.drop = true, drop
	q.cond.Signal()
}

func (q *queue) take() []float32 {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.pending) == 0 && !q.end && !q.drop {
		q.cond.Wait()
	}
	if q.drop || len(q.pending) == 0 {
		return nil
	}
	s := q.pending[0]
	q.pending[0] = nil
	q.pending, q.samples = q.pending[1:], q.samples-len(s)
	return s
}

func (q *queue) decode(rec Recognizer, emit func(string) bool) {
	defer close(q.done)
	for s := q.take(); s != nil; s = q.take() {
		text, err := rec.Transcribe(s)
		q.mu.Lock()
		dropped := q.drop
		q.mu.Unlock()
		if dropped {
			return
		}
		if err != nil {
			q.err = fmt.Errorf("listen: transcribe: %w", err)
			return
		}
		if text = strings.TrimSpace(text); text != "" && !emit(text) {
			return
		}
	}
}

func Run(ctx context.Context, frames <-chan []float32, stop func() error, seg Segmenter, rec Recognizer, emit func(string) bool) error {
	q := &queue{done: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	go q.decode(rec, emit)
	seg.Reset()
	stop = sync.OnceValue(stop)
	abort := func(err error) error {
		q.finish(true)
		if stopErr := stop(); stopErr != nil && !errors.Is(err, stopErr) {
			err = errors.Join(err, stopErr)
		}
		if onAbort != nil {
			onAbort()
		}
		<-q.done
		return err
	}
	heard := 0
	pull := func() error {
		for s, ok := seg.Next(); ok; s, ok = seg.Next() {
			heard = 0
			if !q.push(s) {
				return ErrBacklog
			}
		}
		return nil
	}
	feed := func(frame []float32) error {
		if !seg.Accept(frame) {
			heard = 0
		} else if heard += len(frame); heard > guardSamples {
			seg.Flush()
		}
		return pull()
	}
live:
	for {
		select {
		case <-ctx.Done():
			break live
		case <-q.done:
			return errors.Join(q.err, stop())
		case frame, ok := <-frames:
			if !ok {
				break live
			}
			if err := feed(frame); err != nil {
				return abort(err)
			}
		}
	}
	if err := stop(); err != nil {
		return abort(err)
	}
drain:
	for {
		select {
		case <-q.done:
			return q.err
		case frame, ok := <-frames:
			if !ok {
				break drain
			}
			if err := feed(frame); err != nil {
				return abort(err)
			}
		default:
			break drain
		}
	}
	seg.Flush()
	if err := pull(); err != nil {
		return abort(err)
	}
	q.finish(false)
	<-q.done
	return q.err
}

func Join(text, phrase string) string {
	if last, _ := utf8.DecodeLastRuneInString(text); text != "" && !unicode.IsSpace(last) {
		return text + " " + phrase
	}
	return text + phrase
}
