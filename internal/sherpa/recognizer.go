package sherpa

import (
	"errors"
	"fmt"
	"slices"

	"github.com/bikemazzell/skald/internal/models"
	"github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

type Recognizer struct {
	rec *sherpa_onnx.OfflineRecognizer
}

func sttPath(dir, name string) string {
	i := slices.IndexFunc(models.Manifest, func(f models.File) bool { return f.Group == "stt" && f.Name == name })
	return models.Path(dir, models.Manifest[i])
}

func NewRecognizer(dir string, threads int) (*Recognizer, error) {
	if missing := models.Missing(dir, "stt"); len(missing) > 0 {
		return nil, fmt.Errorf("sherpa: stt model %s is missing: run skald fetch stt", missing[0].Name)
	}
	rec := sherpa_onnx.NewOfflineRecognizer(&sherpa_onnx.OfflineRecognizerConfig{
		FeatConfig: sherpa_onnx.FeatureConfig{SampleRate: 16000, FeatureDim: 128},
		ModelConfig: sherpa_onnx.OfflineModelConfig{
			Transducer: sherpa_onnx.OfflineTransducerModelConfig{
				Encoder: sttPath(dir, "encoder-model.int8.onnx"),
				Decoder: sttPath(dir, "decoder.int8.onnx"),
				Joiner:  sttPath(dir, "joiner.int8.onnx"),
			},
			Tokens:     sttPath(dir, "vocab.txt"),
			NumThreads: threads,
			ModelType:  "nemo_transducer",
		},
		DecodingMethod: "greedy_search",
	})
	if rec == nil {
		return nil, errors.New("sherpa: cannot load the stt model")
	}
	return &Recognizer{rec: rec}, nil
}

func (r *Recognizer) Transcribe(samples []float32) (string, error) {
	if r.rec == nil {
		return "", errors.New("sherpa: recognizer is closed")
	}
	stream := sherpa_onnx.NewOfflineStream(r.rec)
	defer sherpa_onnx.DeleteOfflineStream(stream)
	stream.AcceptWaveform(16000, samples)
	r.rec.Decode(stream)
	return stream.GetResult().Text, nil
}

func (r *Recognizer) Close() {
	if r.rec != nil {
		sherpa_onnx.DeleteOfflineRecognizer(r.rec)
		r.rec = nil
	}
}
