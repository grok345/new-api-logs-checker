package query

import (
	"testing"

	"github.com/grok345/new-api-logs-checker/internal/settings"
)

func TestModelMergerDefaults(t *testing.T) {
	mm := NewModelMerger(settings.Default().Metrics.ModelMerge)
	cases := map[string]string{
		"gemini-3.8-flash-1":             "gemini-3.8-flash",
		"gemini-3.8-flash-2":             "gemini-3.8-flash",
		"gemini-3.8-flash":               "gemini-3.8-flash",
		"gemini-4-hydrogen-1":            "gemini-4-hydrogen",
		"gpt-4":                          "gpt-4",                          // base "gpt" has no digit: kept
		"gemini-2.5-flash-preview-05-20": "gemini-2.5-flash-preview-05-20", // two-digit date suffix: kept
		"claude-3-5-sonnet-20241022":     "claude-3-5-sonnet-20241022",
		"model-x-up":                     "model-x-up",
		"1":                              "1",
	}
	for in, want := range cases {
		if got := mm.Merge(in); got != want {
			t.Errorf("Merge(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestModelMergerRules(t *testing.T) {
	mm := NewModelMerger(settings.ModelMerge{Enabled: true, Suffixes: []string{"-[0-9]$", "-(free|beta)$"}, Exclude: []string{"claude-*"}})
	if mm.Merge("claude-opus-4-1") != "claude-opus-4-1" {
		t.Fatal("excluded model must not be merged")
	}
	if mm.Merge("gemini-3-flash-free") != "gemini-3-flash" {
		t.Fatal("second rule")
	}
	if NewModelMerger(settings.ModelMerge{Enabled: false, Suffixes: []string{"-[0-9]$"}}).Merge("gemini-3-flash-1") != "gemini-3-flash-1" {
		t.Fatal("disabled")
	}
	var nilMerger *ModelMerger
	if nilMerger.Merge("a-1") != "a-1" {
		t.Fatal("nil merger is identity")
	}
	s := settings.Default()
	s.Metrics.ModelMerge.Suffixes = []string{"(["}
	if s.Validate() == nil {
		t.Fatal("invalid regex must be rejected")
	}
}
