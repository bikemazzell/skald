//go:build ignore

package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/bikemazzell/skald/internal/models"
	"github.com/bikemazzell/skald/internal/sherpa"
)

const hz = 16000

var sentences = []struct{ lang, text string }{
	{"en", "The quick brown fox jumps over the lazy dog near the river bank."},
	{"de", "Heute ist das Wetter in Berlin sonnig und angenehm warm."},
	{"sl", "Danes je v Ljubljani lep in sončen dan."},
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "fixtures:", err)
		os.Exit(1)
	}
}

func run() error {
	voice, err := sherpa.NewVoice(models.Dir("", os.Getenv), 8)
	if err != nil {
		return err
	}
	defer voice.Close()
	for _, s := range sentences {
		samples, rate, err := voice.Say(s.text, s.lang)
		if err != nil {
			return err
		}
		pcm := quantize(resample(samples, rate))
		if err := os.WriteFile(filepath.Join("testdata", s.lang+".wav"), wavBytes(pcm), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join("testdata", s.lang+".txt"), []byte(s.text), 0o644); err != nil {
			return err
		}
		var peak, energy float64
		for _, v := range pcm {
			x := float64(v) / 32768
			peak = math.Max(peak, math.Abs(x))
			energy += x * x
		}
		fmt.Printf("%s.wav: voice %d Hz %d samples; wav %d Hz %d samples %.2f s; peak %.3f rms %.4f\n",
			s.lang, rate, len(samples), hz, len(pcm), float64(len(pcm))/hz, peak, math.Sqrt(energy/float64(len(pcm))))
	}
	return nil
}

func resample(samples []float32, from int) []float32 {
	out := make([]float32, len(samples)*hz/from)
	for i := range out {
		p := float64(i) * float64(from) / hz
		lo := int(p)
		hi := min(lo+1, len(samples)-1)
		out[i] = samples[lo] + float32(p-float64(lo))*(samples[hi]-samples[lo])
	}
	return out
}

func quantize(samples []float32) []int16 {
	pcm := make([]int16, len(samples))
	for i, s := range samples {
		pcm[i] = int16(math.Round(math.Max(-1, math.Min(1, float64(s))) * 32767))
	}
	return pcm
}

func wavBytes(pcm []int16) []byte {
	b := make([]byte, 44+2*len(pcm))
	copy(b[0:], "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+2*len(pcm)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], hz)
	binary.LittleEndian.PutUint32(b[28:], hz*2)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(2*len(pcm)))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[44+2*i:], uint16(v))
	}
	return b
}
