package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/bikemazzell/skald/internal/audio"
	"github.com/bikemazzell/skald/internal/clip"
	"github.com/bikemazzell/skald/internal/gui"
	"github.com/bikemazzell/skald/internal/listen"
	"github.com/bikemazzell/skald/internal/models"
	"github.com/bikemazzell/skald/internal/sherpa"
	sherpa_onnx "github.com/k2-fsa/sherpa-onnx-go-linux/v2"
)

var version = "dev"
var capture = audio.Capture
var openGUI = gui.Run

func main() {
	os.Setenv("ORT_DISABLE_TELEMETRY", "1")
	ctx, _ := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

type options struct {
	dir, wav                     string
	threads                      int
	once, clipboard, showVersion bool
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "fetch":
			return fetch(ctx, args[1:], stderr)
		case "gui":
			return runGUI(ctx, args[1:], stderr)
		}
	}
	fs := flag.NewFlagSet("skald", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var o options
	fs.BoolVar(&o.clipboard, "c", false, "keep the session transcript on the clipboard")
	fs.BoolVar(&o.once, "once", false, "print one phrase, then exit")
	fs.BoolVar(&o.showVersion, "version", false, "print the version and exit")
	fs.IntVar(&o.threads, "threads", 8, "recognizer threads")
	fs.StringVar(&o.dir, "models", "", "model directory")
	fs.StringVar(&o.wav, "wav", "", "transcribe this 16 kHz WAV file instead of the microphone")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "skald: unexpected argument %q\n", fs.Arg(0))
		return 2
	}
	if o.showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}
	if o.threads < 1 {
		fmt.Fprintln(stderr, "skald: threads must be positive")
		return 2
	}
	dir, err := filepath.Abs(models.Dir(o.dir, os.Getenv))
	if err != nil {
		fmt.Fprintln(stderr, "skald: model directory:", err)
		return 2
	}
	o.dir = dir
	return transcribe(ctx, o, stdout, stderr)
}

func transcribe(ctx context.Context, o options, stdout, stderr io.Writer) int {
	if missing := models.Missing(o.dir, "stt"); len(missing) > 0 {
		fmt.Fprintf(stderr, "missing model: %s; run: skald fetch stt\n", missing[0].Name)
		return 2
	}
	fail := func(code int, err error) int {
		fmt.Fprintln(stderr, "skald:", err)
		return code
	}
	start := time.Now()
	rec, err := sherpa.NewRecognizer(o.dir, o.threads)
	if err != nil {
		return fail(2, err)
	}
	defer rec.Close()
	vad, err := sherpa.NewVAD(o.dir)
	if err != nil {
		return fail(2, err)
	}
	defer vad.Close()
	fmt.Fprintf(stderr, "model loaded in %.1fs\n", time.Since(start).Seconds())

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wait func() error
	var frames <-chan []float32
	if o.wav == "" {
		frames, wait, err = capture(ctx)
	} else {
		frames, wait, err = wavFrames(ctx, o.wav)
	}
	if err != nil {
		return fail(2, err)
	}
	fmt.Fprintln(stderr, "listening")

	text, emitErr, copying := "", error(nil), o.clipboard
	emit := func(phrase string) bool {
		if _, emitErr = fmt.Fprintln(stdout, phrase); emitErr == nil && copying {
			text = listen.Join(text, phrase)
			if emitErr = clip.Copy(text); errors.Is(emitErr, clip.ErrNoClipboard) {
				fmt.Fprintln(stderr, "warning: clipboard:", emitErr)
				copying, emitErr = false, nil
			}
		}
		return emitErr == nil && !o.once
	}
	err = listen.Run(ctx, frames, func() error { cancel(); return wait() }, vad, rec, emit)
	err = errors.Join(err, emitErr)
	if err != nil {
		return fail(1, err)
	}
	return 0
}

func wavFrames(ctx context.Context, path string) (<-chan []float32, func() error, error) {
	wave := sherpa_onnx.ReadWave(path)
	switch {
	case wave == nil:
		return nil, nil, fmt.Errorf("%s: cannot read it as a WAV file with samples", path)
	case wave.SampleRate != 16000:
		return nil, nil, fmt.Errorf("%s: %d samples per second, want 16000", path, wave.SampleRate)
	}
	frames := make(chan []float32)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(frames)
		for frame := range slices.Chunk(wave.Samples, 512) {
			if ctx.Err() != nil {
				return
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	return frames, func() error { <-done; return nil }, nil
}

func fetch(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("fetch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	groups := map[string][]string{"": {"stt"}, "stt": {"stt"}, "tts": {"tts"}, "all": {"stt", "tts"}}[fs.Arg(0)]
	if groups == nil || fs.NArg() > 1 {
		fmt.Fprintf(stderr, "skald: fetch [stt|tts|all], got %q\n", fs.Args())
		return 2
	}
	dir := models.Dir("", os.Getenv)
	for _, group := range groups {
		if err := models.Fetch(ctx, http.DefaultClient, dir, group, stderr); err != nil {
			fmt.Fprintln(stderr, "skald:", err)
			return 1
		}
	}
	fmt.Fprintf(stderr, "run: modelsieve-scan %s\nModelSieve does not parse .onnx files.\n", dir)
	return 0
}

func runGUI(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("gui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("models", "", "model directory")
	threads := fs.Int("threads", 8, "recognizer threads")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || *threads < 1 {
		fmt.Fprintln(stderr, "skald gui: expected flags only and a positive thread count")
		return 2
	}
	root, err := filepath.Abs(models.Dir(*dir, os.Getenv))
	if err != nil {
		fmt.Fprintln(stderr, "skald gui: model directory:", err)
		return 2
	}
	if err := openGUI(ctx, root, *threads); err != nil {
		fmt.Fprintln(stderr, "skald gui:", err)
		return 1
	}
	return 0
}
