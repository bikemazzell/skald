package sherpa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bikemazzell/skald/internal/models"
	"github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

func fixture(t testing.TB, lang string) (samples []float32, text string) {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata")
	wave := sherpa_onnx.ReadWave(filepath.Join(dir, lang+".wav"))
	if wave == nil {
		t.Fatalf("ReadWave(%s.wav) = nil", lang)
	}
	if wave.SampleRate != 16000 {
		t.Fatalf("%s.wav has %d samples per second, want 16000", lang, wave.SampleRate)
	}
	ref, err := os.ReadFile(filepath.Join(dir, lang+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return wave.Samples, strings.TrimSpace(string(ref))
}

func testRecognizer(t testing.TB, threads int) *Recognizer {
	t.Helper()
	dir := models.Dir("", os.Getenv)
	requireModels(t, dir, "stt")
	rec, err := NewRecognizer(dir, threads)
	if err != nil {
		t.Fatalf("NewRecognizer(%q, %d) = %v", dir, threads, err)
	}
	t.Cleanup(rec.Close)
	return rec
}

func emptySTTDir(t *testing.T, skip string) string {
	t.Helper()
	dir := t.TempDir()
	for _, f := range models.Manifest {
		if f.Group != "stt" || f.Name == skip {
			continue
		}
		path := models.Path(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		err = file.Truncate(f.Size)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func sttDirWithout(t *testing.T, lacking string) string {
	t.Helper()
	dir := emptySTTDir(t, lacking)
	if missing := models.Missing(dir, "stt"); len(missing) != 1 || missing[0].Name != lacking {
		t.Fatalf("Missing lists %v, want only %s", missing, lacking)
	}
	return dir
}

func TestNewRecognizerMissingFile(t *testing.T) {
	const name = "encoder-model.int8.onnx.data"
	_, err := NewRecognizer(sttDirWithout(t, name), 1)
	if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "skald fetch stt") {
		t.Fatalf("NewRecognizer without %s = %v, want an error that names the file and says \"skald fetch stt\"", name, err)
	}
}

func TestNewRecognizerEmptyModel(t *testing.T) {
	_, err := NewRecognizer(emptySTTDir(t, ""), 1)
	if err == nil || !strings.Contains(err.Error(), "cannot load the stt model") {
		t.Fatalf("NewRecognizer over empty model files = %v, want an error that says \"cannot load the stt model\"", err)
	}
}

func TestRecognizerLanguages(t *testing.T) {
	rec := testRecognizer(t, 4)
	for _, lang := range []string{"en", "de", "sl"} {
		t.Run(lang, func(t *testing.T) {
			samples, ref := fixture(t, lang)
			text, err := rec.Transcribe(samples)
			if err != nil {
				t.Fatalf("Transcribe(%s.wav) = %v", lang, err)
			}
			if got := wer(ref, text); got > 0.15 {
				t.Errorf("Transcribe(%s.wav) = %q, WER %.3f against %q, want 0.15 or less", lang, text, got, ref)
			}
		})
	}
}

func TestTranscribeAfterClose(t *testing.T) {
	rec := testRecognizer(t, 1)
	rec.Close()
	rec.Close()
	if _, err := rec.Transcribe(nil); err == nil {
		t.Error("Transcribe after Close = <nil> error, want an error")
	}
}
