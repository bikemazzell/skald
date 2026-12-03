package models

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func env(kv ...string) func(string) string {
	return func(key string) string {
		for _, pair := range kv {
			if k, v, _ := strings.Cut(pair, "="); k == key {
				return v
			}
		}
		return ""
	}
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func useManifest(t *testing.T, files []File) {
	t.Helper()
	saved := Manifest
	Manifest = files
	t.Cleanup(func() { Manifest = saved })
}

func manifestFile(t *testing.T, name string) File {
	t.Helper()
	for _, f := range Manifest {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("the manifest has no file named %s", name)
	return File{}
}

func listNames(files []File) []string {
	var names []string
	for _, f := range files {
		names = append(names, f.Name)
	}
	return names
}

func TestDirFlagWins(t *testing.T) {
	got := Dir("/x", env("XDG_DATA_HOME=/d", "HOME=/h"))
	if got != "/x" {
		t.Errorf("Dir(\"/x\") = %q, want /x", got)
	}
}

func TestDirUsesXDG(t *testing.T) {
	got := Dir("", env("XDG_DATA_HOME=/d", "HOME=/h"))
	if got != "/d/skald/models" {
		t.Errorf("Dir with XDG_DATA_HOME=/d = %q, want /d/skald/models", got)
	}
}

func TestDirFallsBackToHome(t *testing.T) {
	for name, getenv := range map[string]func(string) string{
		"unset": env("HOME=/h"),
		"empty": env("XDG_DATA_HOME=", "HOME=/h"),
	} {
		if got := Dir("", getenv); got != "/h/.local/share/skald/models" {
			t.Errorf("Dir with %s XDG_DATA_HOME = %q, want /h/.local/share/skald/models", name, got)
		}
	}
}

func TestManifestPinned(t *testing.T) {
	const rev = "/resolve/fa588e9f87f1b9ad0ca2e2d8f7eaf84dc3803581/"
	for _, f := range Manifest {
		if strings.Contains(f.URL, "huggingface.co") && !strings.Contains(f.URL, rev) {
			t.Errorf("%s: URL %q lacks the pinned revision", f.Name, f.URL)
		}
		if !strings.HasPrefix(f.URL, "https://") {
			t.Errorf("%s: URL %q is not HTTPS", f.Name, f.URL)
		}
		if _, err := hex.DecodeString(f.SHA256); err != nil || len(f.SHA256) != 64 {
			t.Errorf("%s: SHA256 %q is not 64 hex characters", f.Name, f.SHA256)
		}
		if f.Size <= 0 {
			t.Errorf("%s: Size %d is not positive", f.Name, f.Size)
		}
		if f.Group != "stt" && f.Group != "tts" {
			t.Errorf("%s: group %q is neither stt nor tts", f.Name, f.Group)
		}
	}
}

func TestArchiveContentsSitInNamedDirectory(t *testing.T) {
	for _, f := range Manifest {
		prefix := strings.TrimSuffix(f.Name, ".tar.bz2") + "/"
		for name := range f.Contents {
			if !strings.HasPrefix(name, prefix) {
				t.Errorf("%s: %q is not under %q", f.Name, name, prefix)
			}
		}
	}
}

func TestMissingListsAbsentAndWrongSize(t *testing.T) {
	dir := t.TempDir()
	good := manifestFile(t, "encoder-model.int8.onnx")
	short := manifestFile(t, "decoder.int8.onnx")
	writeFile(t, filepath.Join(dir, "stt", good.Name), make([]byte, good.Size))
	writeFile(t, filepath.Join(dir, "stt", short.Name), make([]byte, short.Size-1))

	var want []string
	for _, f := range Manifest {
		if f.Group == "stt" && f.Name != good.Name {
			want = append(want, f.Name)
		}
	}
	if got := listNames(Missing(dir, "stt")); !slices.Equal(got, want) {
		t.Errorf("Missing = %v, want %v", got, want)
	}
}

func TestMissingArchiveChecksContents(t *testing.T) {
	dir := t.TempDir()
	archive := File{Group: "tts", Name: "m.tar.bz2", Contents: map[string]int64{"a/b.txt": 1, "a/c.txt": 1}}
	useManifest(t, []File{archive})
	root := Path(dir, archive)

	if got := listNames(Missing(dir, "tts")); !slices.Equal(got, []string{"m.tar.bz2"}) {
		t.Errorf("before the extraction Missing = %v, want [m.tar.bz2]", got)
	}
	writeFile(t, filepath.Join(root, "a", "b.txt"), []byte("b"))
	if got := listNames(Missing(dir, "tts")); !slices.Equal(got, []string{"m.tar.bz2"}) {
		t.Errorf("without a/c.txt Missing = %v, want [m.tar.bz2]", got)
	}
	writeFile(t, filepath.Join(root, "a", "c.txt"), []byte("cc"))
	if got := listNames(Missing(dir, "tts")); !slices.Equal(got, []string{"m.tar.bz2"}) {
		t.Errorf("with a wrong-size a/c.txt Missing = %v, want [m.tar.bz2]", got)
	}
	writeFile(t, filepath.Join(root, "a", "c.txt"), []byte("c"))
	if got := Missing(dir, "tts"); len(got) != 0 {
		t.Errorf("with every entry in place Missing = %v, want none", listNames(got))
	}
}

func TestMissingArchiveChecksDirectory(t *testing.T) {
	archive := File{Group: "tts", Name: "m.tar.bz2", Contents: map[string]int64{}}
	useManifest(t, []File{archive})
	dir := t.TempDir()
	if got := listNames(Missing(dir, "tts")); !slices.Equal(got, []string{"m.tar.bz2"}) {
		t.Errorf("without an extracted directory Missing = %v, want [m.tar.bz2]", got)
	}
	if err := os.MkdirAll(Path(dir, archive), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := Missing(dir, "tts"); len(got) != 0 {
		t.Errorf("with an extracted directory Missing = %v, want none", listNames(got))
	}
}

func TestMissingListsDirectoryInPlaceOfFile(t *testing.T) {
	dir := t.TempDir()
	entry := filepath.Join(dir, "stt", "m.onnx")
	if err := os.MkdirAll(entry, 0o755); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(entry)
	if err != nil {
		t.Fatal(err)
	}
	plain := File{Group: "stt", Name: "m.onnx", Size: info.Size()}
	archive := File{Group: "tts", Name: "m.tar.bz2", Contents: map[string]int64{"m.onnx": info.Size()}}
	useManifest(t, []File{plain, archive})
	if err := os.MkdirAll(filepath.Join(Path(dir, archive), "m.onnx"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := listNames(Missing(dir, "stt")); !slices.Equal(got, []string{"m.onnx"}) {
		t.Errorf("Missing with a directory in place of the plain file = %v, want [m.onnx]", got)
	}
	if got := listNames(Missing(dir, "tts")); !slices.Equal(got, []string{"m.tar.bz2"}) {
		t.Errorf("Missing with a directory in place of an archive entry = %v, want [m.tar.bz2]", got)
	}
}

func TestMissingKeepsManifest(t *testing.T) {
	useManifest(t, []File{
		{Group: "stt", Name: "m.onnx"},
		{Group: "tts", Name: "a.tar.bz2", Contents: map[string]int64{}},
	})
	Missing(t.TempDir(), "stt")
	if got := listNames(Manifest); !slices.Equal(got, []string{"m.onnx", "a.tar.bz2"}) {
		t.Errorf("Missing changed the manifest to %v, want [m.onnx a.tar.bz2]", got)
	}
}

func TestPath(t *testing.T) {
	plain := manifestFile(t, "vocab.txt")
	if got := Path("/m", plain); got != "/m/stt/vocab.txt" {
		t.Errorf("Path of a plain file = %q, want /m/stt/vocab.txt", got)
	}
	archive := File{Group: "tts", Name: "m.tar.bz2", Contents: map[string]int64{}}
	if got := Path("/m", archive); got != "/m/tts/m" {
		t.Errorf("Path of an archive = %q, want /m/tts/m", got)
	}
}
