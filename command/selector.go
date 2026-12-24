package command

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kfet/acp-kit/client"
)

// latestSuffix ends the short selector form, provider/family/latest.
const latestSuffix = "/latest"

// maxVersionDigits is the longest digit run that is a version part. A
// longer run is a date (20251101, 2025) or a build stamp (0613).
const maxVersionDigits = 3

// ErrModelsUnknown means that a selector cannot be resolved yet: the
// agent has not reported its models.
var ErrModelsUnknown = errors.New("the agent has not listed its models yet")

// ErrNoModelMatch means that no available model matches a selector.
var ErrNoModelMatch = errors.New("no available model matches")

// IsSelector reports whether s selects the newest model of a family
// instead of naming one model. See LatestModel for the two forms.
func IsSelector(s string) bool {
	return strings.Contains(s, "*") || strings.HasSuffix(strings.ToLower(s), latestSuffix)
}

// SelectModelID turns a configured model value into an exact model id.
// A plain id, and a selector that is itself an available id, is returned
// as it is. The error wraps ErrModelsUnknown or ErrNoModelMatch.
//
// The agent does not know selectors, so send it only the result. To make a
// conversation follow the newest model, store the selector and resolve it
// at each turn, as convo.Manager does.
func SelectModelID(all []client.ModelInfo, s string) (string, error) {
	if !IsSelector(s) {
		return s, nil
	}
	if len(all) == 0 {
		return "", fmt.Errorf("%q: %w", s, ErrModelsUnknown)
	}
	for _, m := range all {
		if m.ID == s {
			return s, nil
		}
	}
	m, ok := LatestModel(all, s)
	if !ok {
		return "", fmt.Errorf("%w %q", ErrNoModelMatch, s)
	}
	return m.ID, nil
}

// LatestModel returns the model with the highest version that matches
// the selector. Case is ignored. The two forms are:
//
//   - "anthropic/claude-opus-*": an id with one '*' where the version is.
//     "anthropic/claude-opus-5-*" stays on 5.x.
//   - "anthropic/opus/latest": provider, family, "latest". The provider
//     may be a prefix that fits one provider only ("anth"). The family is
//     the end of the id before the version ("opus" ~ claude-opus-5-6).
//
// The version is digit runs of 1 to 3 digits, joined by '-' or '.', and
// the parts compare as numbers: 5.10 is newer than 5.9. Thus dated ids
// and variants (-fast, -thinking, :batch) never match, unless the
// selector itself names the variant ("claude-opus-*:batch").
func LatestModel(all []client.ModelInfo, selector string) (client.ModelInfo, bool) {
	version := matcher(all, strings.ToLower(selector))
	var best client.ModelInfo
	var bestV []int
	for _, m := range all {
		if v := version(strings.ToLower(m.ID)); v != nil && newer(v, bestV) {
			best, bestV = m, v
		}
	}
	return best, bestV != nil
}

// matcher returns the function that gives the version of a lower-case
// id, or nil when the id does not match the selector.
func matcher(all []client.ModelInfo, sel string) func(id string) []int {
	none := func(string) []int { return nil }
	if before, after, ok := strings.Cut(sel, "*"); ok {
		return func(id string) []int {
			rest, ok := strings.CutPrefix(id, before)
			if !ok {
				return nil
			}
			if rest, ok = strings.CutSuffix(rest, after); !ok {
				return nil
			}
			return parseVersion(rest)
		}
	}
	prov, family, ok := splitProvider(strings.TrimSuffix(sel, latestSuffix))
	if !ok || prov == "" || family == "" {
		return none
	}
	if prov, ok = findProvider(all, prov); !ok {
		return none
	}
	return func(id string) []int {
		p, model, _ := splitProvider(id)
		// The leading '-' makes the family start at a name boundary.
		i := strings.LastIndex("-"+model, "-"+family+"-")
		if p != prov || i < 0 {
			return nil
		}
		return parseVersion(model[i+len(family)+1:])
	}
}

// findProvider returns the provider that q names: the exact one, else
// the only one that starts with q.
func findProvider(all []client.ModelInfo, q string) (string, bool) {
	found := ""
	for _, m := range all {
		p, _, _ := splitProvider(strings.ToLower(m.ID))
		if p == q {
			return p, true
		}
		if !strings.HasPrefix(p, q) || p == found {
			continue
		}
		if found != "" {
			// Ambiguous, but an exact match may still follow.
			found = "*"
			continue
		}
		found = p
	}
	return found, found != "" && found != "*"
}

// parseVersion reads 5, 5-6 or 5.6. It returns nil for anything else.
func parseVersion(s string) []int {
	var v []int
	for _, part := range strings.Split(strings.ReplaceAll(s, "-", "."), ".") {
		if part == "" || len(part) > maxVersionDigits || strings.Trim(part, "0123456789") != "" {
			return nil
		}
		n, _ := strconv.Atoi(part) // at most 3 digits: cannot fail
		v = append(v, n)
	}
	return v
}

// newer reports whether version a is higher than b. On equal leading
// parts the longer one is higher: 5.1 is newer than 5.
func newer(a, b []int) bool {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return len(a) > len(b)
}
