package clip

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
)

var ErrNoClipboard = errors.New("clip: no clipboard tool")

func Command(getenv func(string) string, lookPath func(string) (string, error)) ([]string, error) {
	args := []string{"xclip", "-selection", "clipboard"}
	if getenv("WAYLAND_DISPLAY") != "" {
		args = []string{"wl-copy"}
	}
	if _, err := lookPath(args[0]); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoClipboard, err)
	}
	return args, nil
}

func Copy(text string) error {
	args, err := Command(os.Getenv, exec.LookPath)
	if err != nil {
		return err
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return fmt.Errorf("clip: %s: %w", args[0], err)
	}
	_, err = io.WriteString(stdin, text)
	if err = errors.Join(err, stdin.Close(), cmd.Wait()); err != nil {
		return fmt.Errorf("clip: %s: %w", args[0], err)
	}
	return nil
}
