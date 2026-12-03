package sherpa

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/bikemazzell/skald/internal/models"
)

func requireModels(t testing.TB, dir, group string) {
	t.Helper()
	if len(models.Missing(dir, group)) == 0 {
		return
	}
	if os.Getenv("SKALD_REQUIRE_MODELS") == "1" {
		t.Fatalf("models missing: run skald fetch %s", group)
	}
	t.Skip("models missing: run skald fetch " + group)
}

func TestLangExtra(t *testing.T) {
	for lang, want := range map[string]string{
		"en": `{"lang":"en"}`,
		"de": `{"lang":"de"}`,
		"sl": `{"lang":"sl"}`,
	} {
		got, err := langExtra(lang)
		if err != nil || string(got) != want {
			t.Errorf("langExtra(%q) = %s, %v, want %s, <nil>", lang, got, err, want)
		}
	}
	for _, lang := range []string{"fr", "", "EN", "de-DE", "en "} {
		if got, err := langExtra(lang); err == nil {
			t.Errorf("langExtra(%q) = %s, <nil>, want an error", lang, got)
		}
	}
}

func TestNewVoiceMissingModel(t *testing.T) {
	_, err := NewVoice(t.TempDir(), 1)
	if err == nil || !strings.Contains(err.Error(), "skald fetch tts") {
		t.Fatalf("NewVoice with an empty dir = %v, want an error that contains \"skald fetch tts\"", err)
	}
}

func TestVoiceSaysEachLanguage(t *testing.T) {
	dir := models.Dir("", os.Getenv)
	requireModels(t, dir, "tts")
	v, err := NewVoice(dir, 4)
	if err != nil {
		t.Fatalf("NewVoice(%q) = %v", dir, err)
	}
	t.Cleanup(v.Close)

	for _, c := range []struct{ lang, text string }{
		{"en", "Good morning."},
		{"de", "Guten Morgen."},
		{"sl", "Dobro jutro."},
	} {
		t.Run(c.lang, func(t *testing.T) {
			samples, rate, err := v.Say(c.text, c.lang)
			if err != nil {
				t.Fatalf("Say(%q, %q) = %v", c.text, c.lang, err)
			}
			if rate <= 0 {
				t.Fatalf("Say(%q, %q) gave sample rate %d, want a positive rate", c.text, c.lang, rate)
			}
			if secs := float64(len(samples)) / float64(rate); secs <= 0.3 {
				t.Errorf("Say(%q, %q) gave %d samples at %d Hz = %.2f s, want more than 0.3 s", c.text, c.lang, len(samples), rate, secs)
			}
			if !slices.ContainsFunc(samples, func(s float32) bool { return s != 0 }) {
				t.Errorf("Say(%q, %q) gave %d samples and every one is zero", c.text, c.lang, len(samples))
			}
		})
	}
	if samples, _, err := v.Say("", "en"); err == nil || samples != nil {
		t.Errorf("Say(\"\", \"en\") = %d samples, %v, want an error and no samples", len(samples), err)
	}
}

func TestVoiceSayRejectsLanguage(t *testing.T) {
	samples, rate, err := (&Voice{}).Say("Bonjour.", "fr")
	if err == nil || !strings.Contains(err.Error(), "fr") || samples != nil || rate != 0 {
		t.Errorf("Say with fr = %d samples, %d Hz, %v, want an error about fr and no samples", len(samples), rate, err)
	}
}

func TestVoiceSayAfterClose(t *testing.T) {
	dir := models.Dir("", os.Getenv)
	requireModels(t, dir, "tts")
	v, err := NewVoice(dir, 1)
	if err != nil {
		t.Fatalf("NewVoice(%q) = %v", dir, err)
	}
	v.Close()
	v.Close()
	if _, _, err := v.Say("Good morning.", "en"); err == nil {
		t.Error("Say after Close = <nil>, want an error")
	}
}
