package models

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

func TestKotlinManifestParity(t *testing.T) {
	path := "../../android/app/src/main/kotlin/dev/skald/keyboard/Models.kt"
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile(`model\("([^"]+)",\s*"([0-9a-f]{64})",\s*(\d+)(?:,\s*[^)]+)?\)`)
	pinned := make(map[string][2]string)
	for _, match := range row.FindAllStringSubmatch(string(source), -1) {
		if _, duplicate := pinned[match[1]]; duplicate {
			t.Errorf("duplicate Kotlin model %q", match[1])
		}
		pinned[match[1]] = [2]string{match[2], match[3]}
	}
	for _, f := range Manifest {
		if f.Group != "stt" {
			continue
		}
		want := [2]string{f.SHA256, strconv.FormatInt(f.Size, 10)}
		if got := pinned[f.Name]; got != want {
			t.Errorf("Kotlin model %q: hash and size %q, want %q", f.Name, got, want)
		}
		delete(pinned, f.Name)
	}
	for name := range pinned {
		t.Errorf("Kotlin model %q is absent from Go STT manifest", name)
	}
}
