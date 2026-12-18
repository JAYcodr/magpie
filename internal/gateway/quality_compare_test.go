package gateway

import (
	"net/http"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/fingerprint"
)

func TestQualityComparison(t *testing.T) {
	const astra = "gpt-6.3-astra"
	for _, tc := range []struct {
		name              string
		baseline, changed bool
		score             float64
		want              string
	}{
		{"A", false, false, 0.9999904682508269, "缺少可比前测"},
		{"B", false, false, 0.9999967926830575, "缺少可比前测"},
		{"change", true, false, .99, "指纹候选变化"},
		{"route", true, true, .99, "不可比"},
		{"low", true, false, .9, "证据不足"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, g, a, b := qualityFixture(t, func(http.ResponseWriter, *http.Request) {})
			g.state.Expected = astra
			g.state.Selected[b.ID] = false
			g.detector = &fingerprint.Detector{Models: []string{astra, fingerprint.Luna}}
			submit := func(name string, score float64) {
				r := qualityRecord{Route: a.route, OK: 3, Expected: astra, Version: a.Version, State: "testing", Batch: batchID(), Started: g.now(), Trigger: "periodic"}
				g.state.Records[a.key()] = r
				g.finish(qualityJob{a, r.Batch}, fingerprint.Summary{Decision: "scored", ProbabilityStatus: "reference_calibrated", Prediction: name, Probability: &score, Valid: 3}, "")
			}
			if tc.baseline {
				submit(astra, .99)
				submit(astra, .99)
			}
			if tc.changed {
				a.Version = "different"
			}
			submit(fingerprint.Luna, tc.score)
			r := g.state.Records[a.key()]
			if !strings.Contains(r.Reason, tc.want) || g.count() != 0 || strings.Contains(r.Reason, "指纹候选变化") != (tc.name == "change") {
				t.Fatal(r.Reason)
			}
			if tc.baseline && g.state.Baselines[a.key()].Summary.Prediction != astra {
				t.Fatal("lost baseline")
			}
		})
	}
}
