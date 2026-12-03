package clip

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const deadman = 5 * time.Second

type env map[string]string

func (e env) get(key string) string { return e[key] }

func tools(installed ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		if slices.Contains(installed, name) {
			return filepath.Join("/usr/bin", name), nil
		}
		return "", exec.ErrNotFound
	}
}

func copyText(t *testing.T, text string) error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- Copy(text) }()
	select {
	case err := <-result:
		return err
	case <-time.After(deadman):
		t.Fatalf("Copy did not return within %v", deadman)
		return nil
	}
}

// PATH holds only the fake directory, so no implementation can reach the real wl-copy or xclip.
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
	if _, err := exec.LookPath(name); err != nil {
		t.Fatalf("the fake %s is not executable: %v", name, err)
	}
}

func TestCommandWayland(t *testing.T) {
	args, err := Command(env{"WAYLAND_DISPLAY": "wayland-0"}.get, tools("wl-copy", "xclip"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"wl-copy"}; !slices.Equal(args, want) {
		t.Errorf("Command = %q, want %q", args, want)
	}
}

func TestCommandX11(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  env
	}{
		{"no Wayland variable", env{}},
		{"empty Wayland variable", env{"WAYLAND_DISPLAY": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := Command(tc.env.get, tools("xclip"))
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{"xclip", "-selection", "clipboard"}; !slices.Equal(args, want) {
				t.Errorf("Command = %q, want %q", args, want)
			}
		})
	}
}

func TestCommandMissing(t *testing.T) {
	for _, tc := range []struct {
		name, installed string
		env             env
	}{
		{"Wayland without wl-copy", "xclip", env{"WAYLAND_DISPLAY": "wayland-0"}},
		{"X11 without xclip", "wl-copy", env{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args, err := Command(tc.env.get, tools(tc.installed))
			if !errors.Is(err, ErrNoClipboard) || !errors.Is(err, exec.ErrNotFound) {
				t.Errorf("Command = %q, %v; want an error that is ErrNoClipboard and exec.ErrNotFound", args, err)
			}
		})
	}
}

func TestCopyPipesText(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	t.Setenv("OUT", out)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", `cat > "$OUT"`)
	if err := copyText(t, "hé"); err != nil {
		t.Fatalf("Copy = %v, want nil", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hé" {
		t.Errorf("wl-copy received %q, want %q", got, "hé")
	}
}

func TestCopyMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	if err := copyText(t, "hé"); !errors.Is(err, ErrNoClipboard) {
		t.Errorf("Copy = %v, want ErrNoClipboard", err)
	}
}

func TestCopyExitStatus(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", "exit 3")
	err := copyText(t, "hé")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("Copy = %v, want exit status 3", err)
	}
}

func TestCopyWriteError(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	fakeTool(t, "wl-copy", "exit 3")
	text := strings.Repeat("a", 2<<20)
	if err := copyText(t, text); !errors.Is(err, syscall.EPIPE) {
		t.Errorf("Copy of 2 MiB to a tool that reads nothing = %v, want EPIPE", err)
	}
}
