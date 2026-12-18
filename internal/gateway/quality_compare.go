package gateway

import (
	"fmt"
	"time"

	"github.com/yetone/magpie/internal/fingerprint"
)

type qualityResult struct {
	Trigger, Previous, Config, Generation, Expected, Engine, Library, Before, After, Reason string
	Threshold                                                                               float64
	Summary                                                                                 fingerprint.Summary
	Remaining                                                                               int
}

func (g *qualityGuard) compare(t qualityTarget, r *qualityRecord) {
	base := g.state.Baselines[t.key()]
	gap := "缺少可比前测"
	if base.Batch != "" {
		gap = "配置或版本不同，前测不可比"
		if base.Expected == r.Expected && base.Version == r.Version && base.Route == r.Route && base.State == "passed" && g.detector.Decide(base.Expected, base.Summary) == "passed" {
			r.Previous = base.Batch
		}
	}
	switch r.State {
	case "passed":
		g.state.Baselines[t.key()] = *r
	case "isolated":
		score := *r.Summary.Probability
		if r.Previous != "" {
			r.Reason = fmt.Sprintf("指纹候选变化：%s → %s，闭集分数 %.6f，变化原因尚未确认", base.Summary.Prediction, r.Summary.Prediction, score)
		} else {
			r.Reason = fmt.Sprintf("指纹与预期不符，预期 %s，疑似 %s，闭集分数 %.6f，%s", r.Expected, r.Summary.Prediction, score, gap)
		}
		if r.OK == 3 {
			r.Reason += "。3/3 题均为 HTTP 200，本批未观察到 529"
		}
	}
}

func (g *qualityGuard) batchEvidence(t qualityTarget, r qualityRecord) {
	result := qualityResult{Trigger: r.Trigger, Previous: r.Previous, Config: qualityHash(r.Version, r.Route, r.Expected), Generation: g.state.Generations[t.ID], Expected: r.Expected, Engine: fingerprint.Engine, Library: fingerprint.Built, Threshold: fingerprint.Threshold, Before: r.Before, After: r.State, Reason: r.Reason, Summary: r.Summary, Remaining: g.count()}
	g.audit(qualityEvidence{Kind: "batch", Source: t.ID[:8], Model: t.Model, Actual: t.Actual, Batch: r.Batch, ElapsedMS: r.ElapsedMS, Result: result})
}

func (g *qualityGuard) alert(key, msg string) {
	now := g.now()
	if last, ok := g.recent[key]; ok && now.Sub(last) >= 0 && now.Sub(last) < 5*time.Minute {
		return
	}
	g.recent[key] = now
	g.state.Events = append([]string{now.Local().Format("01-02 15:04:05") + "  " + msg}, g.state.Events...)
	g.state.Events = g.state.Events[:min(60, len(g.state.Events))]
	if g.notify != nil {
		go g.notify(msg)
	}
}
