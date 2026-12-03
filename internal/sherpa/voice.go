package sherpa

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bikemazzell/skald/internal/models"
	"github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

type Voice struct{ tts *sherpa_onnx.OfflineTts }

func langExtra(lang string) (json.RawMessage, error) {
	switch lang {
	case "en", "de", "sl":
		return json.Marshal(map[string]string{"lang": lang})
	}
	return nil, fmt.Errorf("sherpa: unsupported language %q", lang)
}

func NewVoice(dir string, threads int) (*Voice, error) {
	if missing := models.Missing(dir, "tts"); len(missing) > 0 {
		return nil, fmt.Errorf("sherpa: tts model %s is missing: run skald fetch tts", missing[0].Name)
	}
	f := models.Manifest[slices.IndexFunc(models.Manifest, func(f models.File) bool { return f.Group == "tts" })]
	root := filepath.Join(models.Path(dir, f), strings.TrimSuffix(f.Name, ".tar.bz2"))
	path := func(name string) string { return filepath.Join(root, name) }
	tts := sherpa_onnx.NewOfflineTts(&sherpa_onnx.OfflineTtsConfig{Model: sherpa_onnx.OfflineTtsModelConfig{
		Supertonic: sherpa_onnx.OfflineTtsSupertonicModelConfig{
			DurationPredictor: path("duration_predictor.int8.onnx"),
			TextEncoder:       path("text_encoder.int8.onnx"),
			VectorEstimator:   path("vector_estimator.int8.onnx"),
			Vocoder:           path("vocoder.int8.onnx"),
			TtsJson:           path("tts.json"),
			UnicodeIndexer:    path("unicode_indexer.bin"),
			VoiceStyle:        path("voice.bin"),
		},
		NumThreads: threads,
	}})
	if tts == nil {
		return nil, errors.New("sherpa: cannot load the tts model")
	}
	return &Voice{tts: tts}, nil
}

func (v *Voice) Say(text, lang string) ([]float32, int, error) {
	extra, err := langExtra(lang)
	if err != nil {
		return nil, 0, err
	}
	if v.tts == nil {
		return nil, 0, errors.New("sherpa: voice is closed")
	}
	audio := v.tts.GenerateWithConfig(text, &sherpa_onnx.GenerationConfig{Extra: extra}, nil)
	if audio == nil {
		return nil, 0, fmt.Errorf("sherpa: tts generated no audio for %q", text)
	}
	return audio.Samples, audio.SampleRate, nil
}

func (v *Voice) Close() {
	if v.tts != nil {
		sherpa_onnx.DeleteOfflineTts(v.tts)
		v.tts = nil
	}
}
