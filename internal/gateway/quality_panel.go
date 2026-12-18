package gateway

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/fingerprint"
)

//go:embed quality.html
var qualityHTML []byte

// QualityHandler is for a dedicated loopback Server. Never mount this panel
// on the shared LAN mux. Install it once, before serving or editing providers.
func (s *Server) QualityHandler(ctx context.Context, path, host, secret, clientKey string, d *fingerprint.Detector, demo bool) http.Handler {
	g := newQuality(path, qualityNotify)
	g.detector = d
	s.quality = g
	changed := make(chan struct{}, 1)
	previous := catalog.Changed
	catalog.Changed = func() {
		if previous != nil {
			previous()
		}
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	g.refresh()
	g.mu.Lock()
	if d == nil {
		for k, r := range g.state.Records {
			r.State = "paused"
			r.Reason = "参考库不可用"
			r.Batch = batchID()
			g.state.Records[k] = r
		}
		g.event("参考库不可用，请校验离线数据并重启。")
	}
	g.enqueue("auto", "")
	g.mu.Unlock()
	go func() {
		timer := time.NewTicker(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				g.trimEvidence()
			case <-changed:
			}
			g.refresh()
		}
	}()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-g.wake:
				s.drainQuality(ctx)
			}
		}
	}()
	business := s.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if host == "" || r.Host != host || secret == "" || clientKey == "" || clientKey == secret || r.Header.Get("Upgrade") != "" {
			http.Error(w, "loopback HTTP only", 403)
			return
		}
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(qualityHTML)
		case "/control":
			if r.Method != "POST" || r.Header.Get("X-Quality-Admin") != secret || r.Header.Get("Origin") != "http://"+host {
				http.Error(w, "forbidden", 403)
				return
			}
			g.control(w, r, demo)
		case "/v1/responses", "/v1/chat/completions", "/v1/models":
			if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" || r.Header.Get("Authorization") != "Bearer "+clientKey {
				http.Error(w, "local client only", 403)
				return
			}
			r.Header.Set("Authorization", "Bearer magpie")
			business.ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

type qualityAction struct {
	Schedule                           *qualitySchedule
	Source                             string
	Since, Until                       time.Time
	Retention                          int
	Action, Expected, Model, ID, Batch string
	Enabled, All                       bool
	Selected                           []string
}

func (g *qualityGuard) control(w http.ResponseWriter, r *http.Request, demo bool) {
	var in qualityAction
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&in) != nil {
		http.Error(w, "bad request", 400)
		return
	}
	if in.Action == "export" {
		g.mu.Lock()
		cutoff := g.cutoff()
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-ndjson")
		if g.export(w, in, cutoff) != nil {
			http.Error(w, "证据不完整", 500)
		}
		return
	}
	if in.Action != "status" {
		g.refresh()
	}
	g.mu.Lock()
	if g.broken && in.Action != "status" {
		g.mu.Unlock()
		http.Error(w, "状态库异常", 409)
		return
	}
	switch in.Action {
	case "save":
		if in.Enabled && (g.detector == nil || !slices.Contains(g.detector.Models, in.Expected) || !slices.ContainsFunc(g.targets, func(t qualityTarget) bool { return t.Model == in.Model })) {
			g.mu.Unlock()
			http.Error(w, "请选择可用型号", 400)
			return
		}
		if in.Schedule != nil {
			if !in.Schedule.valid() || in.Retention < 1 || in.Retention > 3650 {
				g.mu.Unlock()
				http.Error(w, "请检查周期、提前窗口、预算和保留天数", 400)
				return
			}
			if g.state.Periodic && !in.Schedule.Periodic {
				for _, r := range g.state.Records {
					if r.Trigger == "periodic" && r.State == "testing" {
						g.cancelAll()
						break
					}
				}
			}
			g.state.qualitySchedule = *in.Schedule
		}
		if g.state.Enabled && !in.Enabled {
			g.stopTasks()
		}
		if in.Retention > 0 && in.Retention <= 3650 {
			g.state.Retention = in.Retention
		}
		g.state.Enabled = in.Enabled
		g.state.All = in.All
		g.state.Selected = map[string]bool{}
		for _, id := range in.Selected {
			if len(id) == 32 {
				g.state.Selected[id] = true
			}
		}
		g.state.Expected = in.Expected
		g.state.Model = in.Model
		g.save()
		g.mu.Unlock()
		g.refresh()
		g.mu.Lock()
	case "cancel":
		g.cancelAll()
	case "all", "selected", "recheck":
		g.enqueue(in.Action, in.ID)
	case "restore":
		if !g.restore(in.ID, in.Batch) {
			g.mu.Unlock()
			http.Error(w, "配置已变化或复检尚未通过", 409)
			return
		}
	case "status":
	default:
		g.mu.Unlock()
		http.Error(w, "unknown action", 400)
		return
	}
	count := g.count()
	periodic, other, next := g.usage()
	type row struct {
		qualityTarget
		Managed  bool
		Record   qualityRecord
		Baseline qualityRecord
	}
	rows := []row{}
	for _, t := range g.targets {
		rows = append(rows, row{t, g.managed(t), g.state.Records[t.key()], g.state.Baselines[t.key()]})
	}
	var models, covered []string
	if g.detector != nil {
		models = g.detector.Models
		for _, m := range models {
			if g.detector.Covers(m) {
				covered = append(covered, m)
			}
		}
	}
	payload, _ := json.Marshal(map[string]any{"state": g.state, "broken": g.broken, "rows": rows, "models": models, "covered": covered, "count": count, "periodic": periodic, "other": other, "next": next, "engine": fingerprint.Engine, "built": fingerprint.Built, "demo": demo})
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Write(payload)
}
