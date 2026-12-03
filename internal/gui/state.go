package gui

import "github.com/bikemazzell/skald/internal/listen"

type mode int

const (
	idle mode = iota
	recording
	speaking
	stopping
)

type state struct {
	text    string
	mode    mode
	status  string
	pending mode
}

func (s *state) press(button mode) (stop, start mode) {
	switch s.mode {
	case stopping:
		return idle, idle
	case idle:
		s.mode = button
		return idle, button
	default:
		stop = s.mode
		s.mode = stopping
		if button != stop {
			s.pending = button
		}
		return stop, idle
	}
}

func (s *state) done() {
	s.mode, s.pending = s.pending, idle
}

func (s *state) appendPhrase(p string) {
	s.text = listen.Join(s.text, p)
}

// Selection offsets count runes, as in Gio's editor.
func (s *state) speakText(selStart, selEnd int) string {
	if selStart == selEnd {
		return s.text
	}
	text := []rune(s.text)
	first := max(0, min(selStart, selEnd))
	last := min(len(text), max(selStart, selEnd))
	if first >= last {
		return ""
	}
	return string(text[first:last])
}
