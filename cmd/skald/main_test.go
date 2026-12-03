package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/bikemazzell/skald/internal/audio"
	"github.com/bikemazzell/skald/internal/models"
	"github.com/gen2brain/malgo"
	sherpa_onnx "github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

func requireModels(t *testing.T, groups ...string) string {
	t.Helper()
	dir := models.Dir("", os.Getenv)
	for _, group := range groups {
		if missing := models.Missing(dir, group); len(missing) > 0 {
			if os.Getenv("SKALD_REQUIRE_MODELS") == "1" {
				t.Fatalf("models missing: run skald fetch %s: %s", group, missing[0].Name)
			}
			t.Skip("models missing: run skald fetch " + group)
		}
	}
	return dir
}

type outcome struct {
	code           int
	stdout, stderr string
}

func (o outcome) lines() []string {
	if o.stdout == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(o.stdout, "\n"), "\n")
}

func runCLI(t *testing.T, args ...string) outcome {
	t.Helper()
	var stdout, stderr bytes.Buffer
	return outcome{run(context.Background(), args, &stdout, &stderr), stdout.String(), stderr.String()}
}

func listenOn(t *testing.T, args ...string) outcome {
	t.Helper()
	return runCLI(t, append([]string{"-models", requireModels(t, "stt")}, args...)...)
}

func fixture(t *testing.T, lang string) []float32 {
	t.Helper()
	wave := sherpa_onnx.ReadWave(filepath.Join("..", "..", "testdata", lang+".wav"))
	if wave == nil {
		t.Fatalf("ReadWave(%s.wav) = nil", lang)
	}
	return wave.Samples
}

func reference(t *testing.T, lang string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "..", "testdata", lang+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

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
		return 1
	}
	d := make([][]int, len(r)+1)
	for i := range d {
		d[i] = make([]int, len(h)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i, rw := range r {
		for j, hw := range h {
			sub := d[i][j]
			if rw != hw {
				sub++
			}
			d[i+1][j+1] = min(d[i][j+1]+1, d[i+1][j]+1, sub)
		}
	}
	return float64(d[len(r)][len(h)]) / float64(len(r))
}

func writeWav(t *testing.T, rate int, samples []float32) string {
	t.Helper()
	data := make([]byte, 44+2*len(samples))
	for i, s := range samples {
		binary.LittleEndian.PutUint16(data[44+2*i:], uint16(int16(math.Round(float64(s)*32767))))
	}
	put32 := func(at int, v uint32) { binary.LittleEndian.PutUint32(data[at:], v) }
	put16 := func(at int, v uint16) { binary.LittleEndian.PutUint16(data[at:], v) }
	copy(data[0:], "RIFF")
	put32(4, uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	put32(16, 16)
	put16(20, 1)
	put16(22, 1)
	put32(24, uint32(rate))
	put32(28, uint32(2*rate))
	put16(32, 2)
	put16(34, 16)
	copy(data[36:], "data")
	put32(40, uint32(len(data)-44))
	path := filepath.Join(t.TempDir(), "input.wav")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func session(t *testing.T, langs ...string) string {
	t.Helper()
	var samples []float32
	for i, lang := range langs {
		if i > 0 {
			samples = append(samples, make([]float32, 16000)...)
		}
		samples = append(samples, fixture(t, lang)...)
	}
	return writeWav(t, 16000, samples)
}

// PATH holds only the fake directory, so no test reaches the real wl-copy or xclip.
func fakeTool(t *testing.T, name, body string) {
	t.Helper()
	dir := t.TempDir()
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Fatal(err)
	}
	script := []byte("#!/bin/sh\n" + body + "\n")
	if err := errors.Join(os.WriteFile(filepath.Join(dir, name), script, 0o755), os.Symlink(cat, filepath.Join(dir, "cat"))); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestRunBadFlagExits2(t *testing.T) {
	got := runCLI(t, "-nope")
	if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "-nope") {
		t.Errorf("run(-nope) = %d, stdout %q, stderr %q; want 2, empty stdout and the flag on stderr", got.code, got.stdout, got.stderr)
	}
}

func TestRunVersion(t *testing.T) {
	got := runCLI(t, "-version")
	if got.code != 0 || got.stdout != version+"\n" {
		t.Errorf("run(-version) = %d, stdout %q, stderr %q; want 0 and %q", got.code, got.stdout, got.stderr, version+"\n")
	}
}

func TestRunRejectsStrayArguments(t *testing.T) {
	for _, args := range [][]string{{"en.wav"}, {"fetch", "stt", "tts"}, {"fetch", "-x"}, {"-wav"}} {
		if got := runCLI(t, args...); got.code != 2 || got.stdout != "" {
			t.Errorf("run(%s) = %d, stdout %q, stderr %q; want 2 and empty stdout", strings.Join(args, " "), got.code, got.stdout, got.stderr)
		}
	}
}

func TestRunMissingModelExits2(t *testing.T) {
	got := runCLI(t, "-models", t.TempDir())
	for _, want := range []string{"missing model:", "skald fetch stt"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr %q lacks %q", got.stderr, want)
		}
	}
	if got.code != 2 || got.stdout != "" {
		t.Errorf("run with an empty models dir = %d, stdout %q; want 2 and empty stdout", got.code, got.stdout)
	}
}

func TestRunTruncatedModelExits2(t *testing.T) {
	const truncated = "joiner.int8.onnx.data"
	real := filepath.Join(requireModels(t, "stt"), "stt")
	dir := filepath.Join(t.TempDir(), "stt")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		dst := filepath.Join(dir, e.Name())
		if e.Name() == truncated {
			err = os.WriteFile(dst, nil, 0o644)
		} else {
			err = os.Symlink(filepath.Join(real, e.Name()), dst)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	got := runCLI(t, "-models", filepath.Dir(dir))
	if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, truncated) {
		t.Errorf("run with an empty %s = %d, stdout %q, stderr %q; want 2, empty stdout and the file name on stderr", truncated, got.code, got.stdout, got.stderr)
	}
}

func TestRunWavPrintsAllPhrases(t *testing.T) {
	got := listenOn(t, "-wav", session(t, "en", "de"))
	lines := got.lines()
	if got.code != 0 || len(lines) != 2 {
		t.Fatalf("run = %d with stdout %q, want 0 and exactly 2 lines; stderr:\n%s", got.code, got.stdout, got.stderr)
	}
	for i, lang := range []string{"en", "de"} {
		if ref := reference(t, lang); wer(ref, lines[i]) > 0.15 {
			t.Errorf("line %d = %q, want a word error rate of 0.15 or less against %q", i+1, lines[i], ref)
		}
	}
	for _, want := range []string{"model loaded in ", "listening"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr %q lacks the status line %q", got.stderr, want)
		}
	}
}

func TestRunOncePrintsOne(t *testing.T) {
	got := listenOn(t, "-once", "-wav", session(t, "en", "sl", "de"))
	lines := got.lines()
	if got.code != 0 || len(lines) != 1 {
		t.Fatalf("run = %d with stdout %q, want 0 and exactly 1 line; stderr:\n%s", got.code, got.stdout, got.stderr)
	}
	if ref := reference(t, "en"); wer(ref, lines[0]) > 0.15 {
		t.Errorf("-once printed %q, want the first phrase with a word error rate of 0.15 or less against %q", lines[0], ref)
	}
}

func clipboardLines(stderr string) (found []string) {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(line, "clipboard") {
			found = append(found, line)
		}
	}
	return found
}

func TestRunClipboardMissingWarnsOnce(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	got := listenOn(t, "-c", "-wav", session(t, "en", "sl", "de"))
	if got.code != 0 || len(got.lines()) != 3 {
		t.Errorf("run = %d with stdout %q, want 0 and exactly 3 lines; stderr:\n%s", got.code, got.stdout, got.stderr)
	}
	if warnings := clipboardLines(got.stderr); len(warnings) != 1 || !strings.Contains(warnings[0], "warning") {
		t.Errorf("stderr holds %d clipboard lines %q, want exactly one warning; stderr:\n%s", len(warnings), warnings, got.stderr)
	}
}

func TestRunClipboardCopiesEachPhrase(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", `cat >> "$OUT"; echo >> "$OUT"`)
	got := listenOn(t, "-c", "-wav", session(t, "en", "sl", "de"))
	lines := got.lines()
	if got.code != 0 || len(lines) != 3 {
		t.Fatalf("run = %d with stdout %q, want 0 and exactly 3 lines; stderr:\n%s", got.code, got.stdout, got.stderr)
	}
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	copies := strings.Split(strings.TrimSuffix(string(text), "\n"), "\n")
	first, two := lines[0], lines[0]+" "+lines[1]
	if want := []string{first, two, two + " " + lines[2]}; !slices.Equal(copies, want) {
		t.Errorf("the copies are %q (%d), want one copy after each phrase, growing as %q", copies, len(copies), want)
	}
}

func TestRunOnceCopiesPhrase(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", `cat > "$OUT"`)
	got := listenOn(t, "-once", "-c", "-wav", session(t, "en", "sl", "de"))
	text, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if lines := got.lines(); got.code != 0 || len(lines) != 1 || string(text) != lines[0] {
		t.Errorf("run(-once -c) = %d with stdout %q and the clipboard %q, want 0, exactly 1 line and that line on the clipboard; stderr:\n%s", got.code, got.stdout, text, got.stderr)
	}
}

func TestRunClipboardFailureExits1(t *testing.T) {
	count := filepath.Join(t.TempDir(), "count")
	t.Setenv("COUNT", count)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", `echo copy >> "$COUNT"; exit 3`)
	got := listenOn(t, "-c", "-wav", session(t, "en", "sl", "de"))
	copies, err := os.ReadFile(count)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(copies), "\n"); got.code != 1 || len(got.lines()) != 1 || n != 1 {
		t.Errorf("run = %d with stdout %q and %d copies, want 1, exactly 1 line and 1 copy: the session stops at the failed copy; stderr:\n%s", got.code, got.stdout, n, got.stderr)
	}
	if !strings.Contains(got.stderr, "exit status 3") || clipboardLines(got.stderr) != nil {
		t.Errorf("stderr %q must report the failed tool and hold no clipboard warning", got.stderr)
	}
}

func TestRunBadWavExits2(t *testing.T) {
	for _, path := range []string{filepath.Join(t.TempDir(), "absent.wav"), writeWav(t, 8000, fixture(t, "en"))} {
		got := listenOn(t, "-wav", path)
		if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, path) {
			t.Errorf("run(-wav %s) = %d, stdout %q, stderr %q; want 2, empty stdout and the path on stderr", path, got.code, got.stdout, got.stderr)
		}
	}
}

type failWriter struct {
	err    error
	writes int
}

func (w *failWriter) Write([]byte) (int, error) {
	w.writes++
	return 0, w.err
}

func TestRunStdoutWriteFails(t *testing.T) {
	out := &failWriter{err: errors.New("disk full")}
	var stderr bytes.Buffer
	args := []string{"-models", requireModels(t, "stt"), "-wav", session(t, "en", "de")}
	if code := run(context.Background(), args, out, &stderr); code != 1 {
		t.Errorf("run with a failing stdout = %d, want 1; stderr:\n%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "disk full") || out.writes != 1 {
		t.Errorf("stderr %q and %d writes, want the write error and 1 write", stderr.String(), out.writes)
	}
}

func TestRunFailedWriteSkipsCopy(t *testing.T) {
	count := filepath.Join(t.TempDir(), "count")
	t.Setenv("COUNT", count)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", `echo copy >> "$COUNT"`)
	out := &failWriter{err: errors.New("disk full")}
	var stderr bytes.Buffer
	args := []string{"-models", requireModels(t, "stt"), "-c", "-wav", session(t, "en", "de")}
	if code := run(context.Background(), args, out, &stderr); code != 1 || out.writes != 1 {
		t.Errorf("run with -c and a failing stdout = %d after %d writes, want 1 after 1 write; stderr:\n%s", code, out.writes, stderr.String())
	}
	if _, err := os.Stat(count); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a phrase that was not printed went to the clipboard (stat error: %v)", err)
	}
}

func TestRunReportsCaptureErrorAndStopsOnce(t *testing.T) {
	frames := make(chan []float32)
	close(frames)
	calls := 0
	capture = func(ctx context.Context, _ ...malgo.Backend) (<-chan []float32, func() error, error) {
		return frames, func() error {
			calls++
			if ctx.Err() == nil {
				t.Error("capture context still active at wait")
			}
			return audio.ErrOverflow
		}, nil
	}
	t.Cleanup(func() { capture = audio.Capture })
	got := listenOn(t)
	if got.code != 1 || !strings.Contains(got.stderr, audio.ErrOverflow.Error()) {
		t.Errorf("run = %+v, want runtime capture error", got)
	}
	if calls != 1 {
		t.Errorf("capture waited %d times, want 1", calls)
	}
}

func TestFetchUnknownGroupExits2(t *testing.T) {
	got := runCLI(t, "fetch", "nope")
	if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "nope") {
		t.Errorf("run(fetch nope) = %d, stdout %q, stderr %q; want 2, empty stdout and the group on stderr", got.code, got.stdout, got.stderr)
	}
}

func TestFetchPresentPrintsReminder(t *testing.T) {
	dir := requireModels(t, "stt")
	got := runCLI(t, "fetch")
	if got.code != 0 || got.stdout != "" {
		t.Errorf("run(fetch) with every file present = %d, stdout %q; want 0 and empty stdout; stderr:\n%s", got.code, got.stdout, got.stderr)
	}
	for _, want := range []string{"modelsieve-scan " + dir, ".onnx"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr %q lacks %q", got.stderr, want)
		}
	}
}

func TestInvalidThreadsRejectedBeforeModelLoad(t *testing.T) {
	for _, n := range []string{"0", "-1"} {
		out := runCLI(t, "-models", t.TempDir(), "-threads", n)
		if out.code != 2 || !strings.Contains(out.stderr, "threads") {
			t.Errorf("threads %s: got %+v, want setup error naming threads", n, out)
		}
	}
}

func TestWAVProducerStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	file := writeWav(t, 16000, make([]float32, 16000))
	frames, wait, err := wavFrames(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	<-frames
	cancel()
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	remaining := 0
	for range frames {
		remaining++
	}
	if remaining > 1 {
		t.Fatalf("sent %d frames after cancel, want at most one in-flight frame", remaining)
	}
}

func TestGUIParsesFlagsAndReturnsWindowError(t *testing.T) {
	old := openGUI
	defer func() { openGUI = old }()
	var dir string
	var threads int
	openGUI = func(_ context.Context, d string, n int) error {
		dir, threads = d, n
		return errors.New("window failed")
	}
	out := runCLI(t, "gui", "-models", "/custom/models", "-threads", "2")
	if dir != "/custom/models" || threads != 2 || out.code != 1 || !strings.Contains(out.stderr, "window failed") {
		t.Fatalf("dir=%q threads=%d result=%+v", dir, threads, out)
	}
}

func TestGUIRejectsInvalidArguments(t *testing.T) {
	old := openGUI
	defer func() { openGUI = old }()
	openGUI = func(context.Context, string, int) error { t.Fatal("window opened for invalid flags"); return nil }
	for _, args := range [][]string{{"gui", "-threads", "0"}, {"gui", "extra"}, {"gui", "-unknown"}} {
		if out := runCLI(t, args...); out.code != 2 {
			t.Errorf("%v: %+v", args, out)
		}
	}
}

func TestGUIResolvesRelativeModelDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	want, err := filepath.Abs("models")
	if err != nil {
		t.Fatal(err)
	}
	old := openGUI
	t.Cleanup(func() { openGUI = old })
	var got string
	openGUI = func(_ context.Context, dir string, _ int) error { got = dir; return nil }
	out := runCLI(t, "gui", "-models", "models")
	if out.code != 0 || got != want {
		t.Fatalf("GUI got %q and %+v, want %q", got, out, want)
	}
}
