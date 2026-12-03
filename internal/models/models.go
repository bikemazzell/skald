package models

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type File struct {
	Group, Name, URL, SHA256 string
	Size                     int64
	Contents                 map[string]int64 // non-nil marks an archive: each required extracted path and its size
}

const (
	hf  = "https://huggingface.co/FluidVoice-Labs/fluid-speech-pro-onnx/resolve/fa588e9f87f1b9ad0ca2e2d8f7eaf84dc3803581/"
	gh  = "https://github.com/k2-fsa/sherpa-onnx/releases/download/"
	tts = "sherpa-onnx-supertonic-3-tts-int8-2026-05-11"
)

var Manifest = []File{
	{Group: "stt", Name: "encoder-model.int8.onnx", URL: hf + "encoder-model.int8.onnx", Size: 955592, SHA256: "07ad77459bd3bb165c2c53e978ed1dfd64c6e129b18af2ec5ee38343be1d4451"},
	{Group: "stt", Name: "encoder-model.int8.onnx.data", URL: hf + "encoder-model.int8.onnx.data", Size: 745971712, SHA256: "d2f8bfbb1fa399f207cde85aa3fabee0d67f6730cb31cbf31832c10de69f9c3c"},
	{Group: "stt", Name: "decoder.int8.onnx", URL: hf + "decoder.int8.onnx", Size: 4797, SHA256: "0bd3e225124a8a90373e500f62516270fd85fdf42237aa569489b232d21cac08"},
	{Group: "stt", Name: "decoder.int8.onnx.data", URL: hf + "decoder.int8.onnx.data", Size: 47251456, SHA256: "632c3cbf59d3e52d2f7f4dda3bf8e28c045f7a3bb3dbef0f44529ba63926efaa"},
	{Group: "stt", Name: "joiner.int8.onnx", URL: hf + "joiner.int8.onnx", Size: 2754, SHA256: "c0e995b659ed5e15fc0c38408ee56cd9a03e6d3329f304c32b9d5017c8cdd381"},
	{Group: "stt", Name: "joiner.int8.onnx.data", URL: hf + "joiner.int8.onnx.data", Size: 6564352, SHA256: "7473427ab99417fae8cf7025ba11507cb5dcc223194bae2f79064dde0936d0af"},
	{Group: "stt", Name: "vocab.txt", URL: hf + "vocab.txt", Size: 93939, SHA256: "d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d"},
	{Group: "stt", Name: "silero_vad.onnx", URL: gh + "asr-models/silero_vad.onnx", Size: 643854, SHA256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"},
	{Group: "tts", Name: tts + ".tar.bz2", URL: gh + "tts-models/" + tts + ".tar.bz2", Size: 128774318, SHA256: "82fa96f91c4ef8abaae3a14a3f4153facf88bed821d1f7331cec2700f432c427", Contents: map[string]int64{
		tts + "/text_encoder.int8.onnx":       36416150,
		tts + "/LICENSE":                      1070,
		tts + "/tts.json":                     8253,
		tts + "/README.md":                    19518,
		tts + "/voice.bin":                    517168,
		tts + "/unicode_indexer.bin":          262144,
		tts + "/duration_predictor.int8.onnx": 3700147,
		tts + "/vector_estimator.int8.onnx":   78400833,
		tts + "/vocoder.int8.onnx":            25991073,
	}},
}

func Dir(flag string, getenv func(string) string) string {
	if flag != "" {
		return flag
	}
	if xdg := getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "skald", "models")
	}
	return filepath.Join(getenv("HOME"), ".local", "share", "skald", "models")
}

func Path(dir string, f File) string {
	if f.Contents != nil {
		return filepath.Join(dir, f.Group, strings.TrimSuffix(f.Name, ".tar.bz2"))
	}
	return filepath.Join(dir, f.Group, f.Name)
}

func inGroup(group string) []File {
	return slices.DeleteFunc(slices.Clone(Manifest), func(f File) bool { return f.Group != group })
}

func Missing(dir, group string) []File {
	return slices.DeleteFunc(inGroup(group), func(f File) bool { return present(dir, f) })
}

func present(dir string, f File) bool {
	dst := Path(dir, f)
	if f.Contents == nil {
		return sizeIs(dst, f.Size)
	}
	if info, err := os.Stat(dst); err != nil || !info.IsDir() {
		return false
	}
	for name, size := range f.Contents {
		if !sizeIs(filepath.Join(dst, name), size) {
			return false
		}
	}
	return true
}

func sizeIs(p string, size int64) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular() && info.Size() == size
}
