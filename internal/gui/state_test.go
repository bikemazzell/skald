package gui

import "testing"

func TestPressRecordWhileSpeaking(t *testing.T) {
	s := state{mode: speaking}
	stop, start := s.press(recording)
	if stop != speaking || start != idle || s.mode != stopping {
		t.Fatalf("stop/start/mode = %v/%v/%v", stop, start, s.mode)
	}
	s.done()
	if s.mode != recording {
		t.Fatalf("mode = %v after Speak stops, want recording", s.mode)
	}
}

func TestPressWhileStoppingIgnored(t *testing.T) {
	s := state{mode: speaking}
	s.press(recording)
	for _, button := range []mode{recording, speaking} {
		before := s
		stop, start := s.press(button)
		if stop != idle || start != idle || s != before {
			t.Fatalf("pressing %v changed stopping state: %v/%v/%+v", button, stop, start, s)
		}
	}
}

func TestPressRecordTogglesOff(t *testing.T) {
	var s state
	stop, start := s.press(recording)
	if stop != idle || start != recording || s.mode != recording {
		t.Fatalf("first press stop/start/mode = %v/%v/%v", stop, start, s.mode)
	}
	stop, start = s.press(recording)
	if stop != recording || start != idle || s.mode != stopping {
		t.Fatalf("second press stop/start/mode = %v/%v/%v", stop, start, s.mode)
	}
	s.done()
	if s.mode != idle {
		t.Fatalf("mode = %v after Record stops, want idle", s.mode)
	}
}

func TestAppendPhraseJoins(t *testing.T) {
	s := state{text: "First.\n"}
	s.appendPhrase("Second.")
	s.appendPhrase("Third.")
	if s.text != "First.\nSecond. Third." {
		t.Fatalf("joined text = %q", s.text)
	}
}

func TestSpeakTextSelection(t *testing.T) {
	s := state{text: "A čaj ö."}
	for _, tc := range []struct {
		start, end int
		want       string
	}{
		{2, 5, "čaj"},
		{5, 2, "čaj"},
		{3, 3, "A čaj ö."},
	} {
		if got := s.speakText(tc.start, tc.end); got != tc.want {
			t.Errorf("selection (%d, %d) = %q, want %q", tc.start, tc.end, got, tc.want)
		}
	}
}
