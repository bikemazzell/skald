package sherpa

import (
	"errors"
	"fmt"

	"github.com/bikemazzell/skald/internal/models"
	"github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

type VAD struct {
	vad *sherpa_onnx.VoiceActivityDetector
}

func NewVAD(dir string) (*VAD, error) {
	if missing := models.Missing(dir, "stt"); len(missing) > 0 {
		return nil, fmt.Errorf("sherpa: stt model %s is missing: run skald fetch stt", missing[0].Name)
	}
	vad := sherpa_onnx.NewVoiceActivityDetector(&sherpa_onnx.VadModelConfig{
		SileroVad: sherpa_onnx.SileroVadModelConfig{
			Model:              sttPath(dir, "silero_vad.onnx"),
			Threshold:          0.5,
			MinSilenceDuration: 0.35,
			MinSpeechDuration:  0.25,
			MaxSpeechDuration:  15,
			WindowSize:         512,
		},
		SampleRate: 16000,
		NumThreads: 1,
	}, 30)
	if vad == nil {
		return nil, errors.New("sherpa: cannot load the vad model")
	}
	return &VAD{vad: vad}, nil
}

func (v *VAD) Accept(frame []float32) bool {
	v.vad.AcceptWaveform(frame)
	return v.vad.IsSpeech()
}

func (v *VAD) Next() ([]float32, bool) {
	if v.vad.IsEmpty() {
		return nil, false
	}
	samples := v.vad.Front().Samples
	v.vad.Pop()
	return samples, true
}

func (v *VAD) Flush() { v.vad.Flush() }

func (v *VAD) Reset() { v.vad.Reset() }

func (v *VAD) Close() {
	if v.vad != nil {
		sherpa_onnx.DeleteVoiceActivityDetector(v.vad)
		v.vad = nil
	}
}
