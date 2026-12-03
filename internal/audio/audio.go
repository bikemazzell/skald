package audio

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/gen2brain/malgo"
)

var ErrOverflow = errors.New("audio: capture buffer overflow")
var errStopped = errors.New("audio: device stopped")

const periodMs = 10

func Capture(ctx context.Context, backends ...malgo.Backend) (<-chan []float32, func() error, error) {
	return capture(ctx, 10*1000/periodMs, backends...)
}

func capture(ctx context.Context, bufFrames int, backends ...malgo.Backend) (<-chan []float32, func() error, error) {
	mctx, err := malgo.InitContext(backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("audio: init context: %w", err)
	}
	frames := make(chan []float32, bufFrames)
	halt := make(chan error, 1)
	dev, err := malgo.InitDevice(mctx.Context, deviceConfig(malgo.Capture, 16000), malgo.DeviceCallbacks{
		Data: func(_, in []byte, count uint32) {
			if count == 0 {
				return
			}
			frame := make([]float32, count)
			for i := range frame {
				frame[i] = math.Float32frombits(binary.NativeEndian.Uint32(in[4*i:]))
			}
			select {
			case frames <- frame:
			default:
				post(halt, ErrOverflow)
			}
		},
		Stop: func() { post(halt, errStopped) },
	})
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("audio: init capture device: %w", err), release(nil, mctx))
	}
	if err := dev.Start(); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("audio: start capture: %w", err), release(dev, mctx))
	}
	done := make(chan struct{})
	var result error
	go func() {
		defer close(done)
		var cause error
		select {
		case <-ctx.Done():
		case cause = <-halt:
		}
		select {
		case err := <-halt:
			if cause == nil {
				cause = err
			}
		default:
		}
		err := release(dev, mctx)
		close(frames)
		result = errors.Join(cause, err)
	}()
	return frames, func() error { <-done; return result }, nil
}

func Play(ctx context.Context, samples []float32, rate int, backends ...malgo.Backend) error {
	mctx, err := malgo.InitContext(backends, malgo.ContextConfig{}, nil)
	if err != nil {
		return fmt.Errorf("audio: init context: %w", err)
	}
	// The Linux backends drop buffered audio on stop, so feed 100 ms of silence after the samples.
	end, served := len(samples)+rate/10, 0
	halt := make(chan error, 1)
	dev, err := malgo.InitDevice(mctx.Context, deviceConfig(malgo.Playback, uint32(rate)), malgo.DeviceCallbacks{
		Data: func(out, _ []byte, count uint32) {
			n := min(int(count), max(len(samples)-served, 0))
			for i := range n {
				binary.NativeEndian.PutUint32(out[4*i:], math.Float32bits(samples[served+i]))
			}
			served += int(count)
			if served >= end {
				post(halt, nil)
			}
		},
		Stop: func() { post(halt, errStopped) },
	})
	if err != nil {
		return errors.Join(fmt.Errorf("audio: init playback device: %w", err), release(nil, mctx))
	}
	if err := dev.Start(); err != nil {
		return errors.Join(fmt.Errorf("audio: start playback: %w", err), release(dev, mctx))
	}
	var cause error
	select {
	case <-ctx.Done():
		cause = ctx.Err()
	case cause = <-halt:
	}
	return errors.Join(cause, release(dev, mctx))
}

func deviceConfig(kind malgo.DeviceType, rate uint32) malgo.DeviceConfig {
	cfg := malgo.DefaultDeviceConfig(kind)
	cfg.SampleRate = rate
	cfg.PeriodSizeInMilliseconds = periodMs
	cfg.Capture.Format, cfg.Capture.Channels = malgo.FormatF32, 1
	cfg.Playback.Format, cfg.Playback.Channels = malgo.FormatF32, 1
	return cfg
}

func release(dev *malgo.Device, mctx *malgo.AllocatedContext) error {
	defer mctx.Free()
	if dev == nil {
		return mctx.Uninit()
	}
	err := dev.Stop()
	dev.Uninit()
	return errors.Join(err, mctx.Uninit())
}

func post(ch chan error, err error) {
	select {
	case ch <- err:
	default:
	}
}
