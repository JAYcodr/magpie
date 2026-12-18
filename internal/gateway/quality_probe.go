package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	lm "github.com/Ikaleio/dubias/sdk/go"
	"github.com/yetone/magpie/internal/fingerprint"
	"github.com/yetone/magpie/internal/provider"
)

type qualityJob struct {
	target qualityTarget
	batch  string
}

// enqueue is called with mu held. Only an explicit recheck of one isolated
// account can open a permit for it. Pending work is never recreated on error.
func (g *qualityGuard) enqueue(action, id string) {
	if g.broken {
		return
	}
	for _, t := range g.targets {
		if !g.managed(t) || id != "" && id != t.ID {
			continue
		}
		k := t.key()
		r := g.state.Records[k]
		if r.State == "testing" || r.State == "queued" || action == "auto" && r.State != "pending" {
			continue
		}
		if g.state.Blocked[t.ID] != "" && (action != "recheck" || id != t.ID) {
			continue
		}
		if action == "selected" && !g.state.Selected[t.ID] {
			continue
		}
		if r.State != "pending" {
			r.Batch = batchID()
		}
		r.Before = r.State
		r.Previous = ""
		r.OK = 0
		r.Generation = g.state.Generations[t.ID]
		r.Trigger = action
		r.State = "queued"
		r.Reason = ""
		r.Summary = fingerprint.Summary{}
		r.ElapsedMS = 0
		if !g.detector.Covers(r.Expected) {
			r.State = "paused"
			r.Reason = "覆盖不足或参考库不可用"
			g.event(t.alias() + " · " + r.Reason)
		} else {
			if action == "periodic" {
				for range 3 {
					g.state.Charges = append(g.state.Charges, probeCharge{Batch: r.Batch, At: g.now().UTC(), Reserved: true, Periodic: true})
				}
			}
			g.jobs = append(g.jobs, qualityJob{t, r.Batch})
		}
		g.state.Records[k] = r
	}
	if len(g.jobs) > 0 {
		select {
		case g.wake <- struct{}{}:
		default:
		}
	}
	g.save()
}

func (g *qualityGuard) cancelAll() {
	if g.stop != nil {
		g.stop()
	}
	g.jobs = nil
	for k, r := range g.state.Records {
		if r.State == "queued" || r.State == "testing" {
			r.State = "paused"
			r.Reason = "已取消"
			r.Batch = batchID()
			g.state.Records[k] = r
		}
	}
	g.save()
}

func (s *Server) drainQuality(ctx context.Context) {
	g := s.quality
	for {
		g.mu.Lock()
		if ctx.Err() == nil {
			g.claim()
		}
		if len(g.jobs) == 0 || ctx.Err() != nil || g.broken {
			g.mu.Unlock()
			return
		}
		j := g.jobs[0]
		g.jobs = g.jobs[1:]
		r := g.state.Records[j.target.key()]
		if r.Batch != j.batch || r.State != "queued" {
			g.mu.Unlock()
			continue
		}
		r.State = "testing"
		r.Started = g.now().UTC()
		g.state.Records[j.target.key()] = r
		run, cancel := context.WithCancel(ctx)
		g.stop = cancel
		g.save()
		g.mu.Unlock()
		summary, why := s.qualityBatch(run, j)
		cancel()
		g.refresh()
		g.mu.Lock()
		g.stop = nil
		g.settle(j.batch)
		g.finish(j, summary, why)
		g.mu.Unlock()
	}
}

func (g *qualityGuard) finish(j qualityJob, summary fingerprint.Summary, why string) {
	t := j.target
	r := g.state.Records[t.key()]
	if r.State == "isolated" && r.Batch == j.batch {
		g.batchEvidence(t, r)
		return
	}
	if g.broken || r.Generation != g.state.Generations[t.ID] || r.Expected != g.state.Expected || r.Batch != j.batch || r.State != "testing" || r.Version != t.Version || r.Route != t.route || !g.managed(t) {
		g.batchEvidence(t, qualityRecord{Batch: j.batch, Version: t.Version, Summary: summary, State: "stale", Reason: "已忽略失效批次"})
		g.event(t.alias() + " · 已忽略失效批次")
		g.save()
		return
	}
	r.Checked = g.now().UTC()
	r.ElapsedMS = r.Checked.Sub(r.Started).Milliseconds()
	r.Summary = summary
	r.State = g.detector.Decide(r.Expected, summary)
	if why != "" {
		r.State = "paused"
		r.Reason = "证据不足，" + why
	} else if r.State == "paused" {
		r.Reason = "证据不足，请复检"
	}
	g.compare(t, &r)
	if r.State == "passed" && g.state.Blocked[t.ID] != "" {
		r.State = "restore"
		r.Reason = "复检通过，待人工恢复"
	}
	g.state.Records[t.key()] = r
	if r.State == "isolated" {
		g.isolate(t, r.Reason)
		g.batchEvidence(t, r)
		return
	}
	g.batchEvidence(t, r)
	if r.State == "paused" && g.count() == 0 {
		g.event("无合格来源，业务请求暂停。")
	}
	if r.Trigger == "periodic" && r.State == "passed" {
		g.save()
		return
	}
	g.alert(t.ID+r.State+summary.Prediction, fmt.Sprintf("%s · 预期 %s · 候选 %s · %s %s · 剩余 %d 个，请在面板查看或复检", t.alias(), r.Expected, summary.Prediction, r.State, r.Reason, g.count()))
	g.save()
}

func (g *qualityGuard) restore(id, batch string) bool {
	for _, t := range g.targets {
		if t.ID != id || !g.managed(t) || g.broken {
			continue
		}
		r := g.state.Records[t.key()]
		if r.Batch != batch || r.State != "restore" || r.Version != t.Version || r.Route != t.route || r.Expected != g.state.Expected || g.detector.Decide(r.Expected, r.Summary) != "passed" {
			return false
		}
		if g.state.Periodic && (r.Checked.After(g.now()) || !g.now().Before(g.deadline(r))) {
			return false
		}
		delete(g.state.Blocked, t.ID)
		r.State = "passed"
		r.Reason = "人工恢复"
		g.state.Records[t.key()] = r
		g.event(t.alias() + " · 已人工恢复")
		g.audit(qualityEvidence{Source: t.ID[:8], Kind: "restore", Batch: batch, Model: t.Model, Actual: t.Actual})
		g.save()
		return !g.broken
	}
	return false
}

func (s *Server) qualityBatch(ctx context.Context, j qualityJob) (fingerprint.Summary, string) {
	challenges, err := lm.GenerateChallenges(3)
	if err != nil || len(challenges) != 3 {
		return fingerprint.Summary{}, "生成挑战失败"
	}
	var outputs []lm.Output
	seen := map[string]bool{}
	for _, ch := range challenges {
		if seen[ch.ID] || seen[ch.Prompt] || ctx.Err() != nil {
			return fingerprint.Summary{}, "批次已中断"
		}
		seen[ch.ID] = true
		seen[ch.Prompt] = true
		q, cancel := context.WithTimeout(ctx, 90*time.Second)
		answer, err := s.qualityAsk(q, j, ch, len(outputs)+1)
		timeout := q.Err() == context.DeadlineExceeded
		cancel()
		if timeout {
			return fingerprint.Summary{}, "探针超时"
		}
		if err != nil {
			return fingerprint.Summary{}, "探针失败或出口不一致"
		}
		outputs = append(outputs, lm.Output{Text: answer, ExpectedCount: ch.ExpectedCount})
	}
	summary, err := s.quality.detector.Analyze(outputs)
	if err != nil {
		return fingerprint.Summary{}, "评分失败"
	}
	return summary, ""
}

func (s *Server) qualityAsk(ctx context.Context, j qualityJob, ch lm.Challenge, question int) (string, error) {
	t := j.target
	g := s.quality
	g.refresh()
	p, m, ok := provider.Resolve(t.Provider + "/" + t.Model)
	if !ok || p.ID != t.Provider || p.OwnModelID(m) != t.Actual {
		return "", errQuality
	}
	proto, api := provider.Responses, lm.APIResponses
	if p.Responses == "" {
		proto, api = provider.Chat, lm.APIChatCompletions
	}
	if p.Base(proto) == "" {
		return "", errQuality
	}
	cs, pl := s.plan(p, m, proto)
	h := http.Header{}
	h.Set(AccountHeader, t.pin)
	cs, _, code, _ := pinTo(h.Get(AccountHeader), cs, pl, proto, false, nil)
	if code != 0 || len(cs) != 1 || qualityID(cs[0].p) != t.ID || cs[0].p.OwnModelID(cs[0].model) != t.Actual {
		return "", errQuality
	}
	p = cs[0].p
	req, err := lm.BuildRequest(lm.DetectConfig{API: api, BaseURL: "https://unused.invalid/v1", APIKey: "unused", Model: t.Actual, Strict: true, Count: 3}, ch.Prompt)
	if err != nil {
		return "", err
	}
	if p.ID == "codex" {
		req.Body["instructions"] = ""
	}
	body, err := json.Marshal(req.Body)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	q, end := g.bind(ctx, t, j.batch, true)
	permitOf(q).evidence.Question = question
	g.mu.Unlock()
	defer end()
	// Do not call Prepare here. It adds Codex instructions and conversation state.
	res, err := s.forwardOnce(q, p, proto, pathOf(proto), body, h)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", errQuality
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxQualityBody+1))
	if err != nil || len(raw) > maxQualityBody || q.Err() != nil || !permitOf(q).sent {
		return "", errQuality
	}
	g.mu.Lock()
	if r := g.state.Records[t.key()]; r.Batch == j.batch && r.State == "testing" {
		r.OK++
		g.state.Records[t.key()] = r
	}
	g.mu.Unlock()
	return fingerprint.Text(raw)
}
