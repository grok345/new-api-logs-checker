package query

import (
	"regexp"
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/settings"
)

// ModelMerger folds alias suffixes of model names for the by-model view,
// e.g. "gemini-3.8-flash-1" → "gemini-3.8-flash".
type ModelMerger struct {
	enabled bool
	res     []*regexp.Regexp
	excl    GlobSet
}

// NewModelMerger compiles the rules (invalid expressions are skipped; they are
// rejected when settings are saved).
func NewModelMerger(m settings.ModelMerge) *ModelMerger {
	mm := &ModelMerger{enabled: m.Enabled, excl: NewGlobSet(m.Exclude)}
	for _, s := range m.Suffixes {
		if re, err := regexp.Compile(s); err == nil {
			mm.res = append(mm.res, re)
		}
	}
	return mm
}

// Merge returns the merged name of model (or model itself).
func (mm *ModelMerger) Merge(model string) string {
	if mm == nil || !mm.enabled || mm.excl.Match(model) {
		return model
	}
	for _, re := range mm.res {
		locs := re.FindAllStringIndex(model, -1)
		if len(locs) == 0 {
			continue
		}
		loc := locs[len(locs)-1]
		if loc[1] != len(model) || loc[0] == 0 || loc[0] == loc[1] {
			continue // only a non-empty suffix, never the whole name
		}
		base := strings.TrimRight(model[:loc[0]], "-_.")
		if base != "" && strings.ContainsAny(base, "0123456789") {
			return base
		}
	}
	return model
}
