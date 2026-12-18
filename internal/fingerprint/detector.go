// Package fingerprint uses only a pinned local Dubias detector.
package fingerprint

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	lm "github.com/Ikaleio/dubias/sdk/go"
)

const (
	Engine    = "Dubias Go v0.3.0"
	Built     = "2026-12-17T10:18:43.421Z"
	Luna      = "gpt-5.6-luna"
	Threshold = 0.95
)

var files = map[string]string{
	"unified_bank.json":   "866ae73584299f1a443399d70ca410a9c3590057a14ee642aa1625f0ae15ed89",
	"shared_detector.bin": "a209ffa4f8b88620c884bbb3ae4494308b2a81d95996672f034413cb759ebf0f",
}

type Detector struct {
	d      *lm.Detector
	Models []string
}

func Load(dir string) (*Detector, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("absolute detector directory required")
	}
	var bank struct {
		Models []struct {
			ID    string
			Count int `json:"response_count"`
		}
	}
	for name, hash := range files {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != hash {
			return nil, errors.New("invalid detector data")
		}
		if name == "unified_bank.json" {
			if err := json.Unmarshal(b, &bank); err != nil {
				return nil, err
			}
		}
	}
	d, err := lm.Load(context.Background(), lm.LoadOptions{Sources: []string{dir}})
	if err != nil || d.BuiltAt() != Built {
		return nil, errors.New("incompatible detector")
	}
	result := &Detector{d: d}
	for _, m := range bank.Models {
		if m.Count > 0 {
			result.Models = append(result.Models, m.ID)
		}
	}
	sort.Strings(result.Models)
	return result, nil
}

// Only pairs verified against both independent three-answer groups from
// the pinned holdout are eligible. Re-evaluate this list with each update.
func (d *Detector) Covers(expected string) bool {
	return d != nil && slices.Contains(d.Models, Luna) && slices.Contains(d.Models, expected) &&
		slices.Contains([]string{"gpt-5.5", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-luna", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.3-astra"}, expected)
}

type Summary struct {
	Decision, Prediction, ProbabilityStatus string
	Probability                             *float64
	Valid                                   int
}

func (d *Detector) Analyze(outputs []lm.Output) (Summary, error) {
	if len(outputs) != 3 {
		return Summary{}, errors.New("incomplete batch")
	}
	a, err := d.d.Analyze(outputs, true)
	if err != nil {
		return Summary{}, err
	}
	return Summary{a.Decision, a.Prediction, a.ProbabilityStatus, a.Probability, a.UsedOutputs}, nil
}
func (d *Detector) Decide(expected string, s Summary) string {
	if !d.Covers(expected) || s.Valid != 3 || s.Decision != "scored" || s.ProbabilityStatus != "reference_calibrated" ||
		s.Probability == nil || !(*s.Probability >= Threshold && *s.Probability <= 1) || !slices.Contains(d.Models, s.Prediction) {
		return "paused"
	}
	if s.Prediction == expected {
		return "passed"
	}
	return "isolated"
}
