package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/fingerprint"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/steady"
)

type qualityTarget struct {
	route                                      string
	workspace                                  [32]byte
	ID, Provider, Kind, Model, Actual, Version string
	On                                         bool
	pin                                        string
}

type qualityRecord struct {
	Generation              string
	Route, Previous, Before string
	OK                      int
	Trigger                 string
	Summary                 fingerprint.Summary
	Started                 time.Time
	ElapsedMS               int64

	Version, Expected, State, Reason, Batch string
	Checked                                 time.Time
}

type qualityState struct {
	Baselines   map[string]qualityRecord
	Generations map[string]string
	qualitySchedule
	Charges         []probeCharge
	Retention       int
	Incomplete      bool
	StopGeneration  string
	Schema          int
	Enabled, All    bool
	Expected, Model string
	Selected        map[string]bool
	Blocked         map[string]string
	Records         map[string]qualityRecord
	Events          []string
}

type qualityGuard struct {
	localKey []byte
	now      func() time.Time
	replays  map[string][]time.Time
	detector *fingerprint.Detector
	jobs     []qualityJob
	wake     chan struct{}
	stop     context.CancelFunc

	mu      sync.Mutex
	scan    sync.Mutex
	path    string
	state   qualityState
	broken  bool
	targets []qualityTarget
	active  map[*qualityPermit]context.CancelFunc
	recent  map[string]time.Time
	notify  func(string)
}

func qualityHash(values ...string) string {
	h := sha256.Sum256([]byte(strings.Join(values, "\x00")))
	return hex.EncodeToString(h[:16])
}
func batchID() string { return rand.Text() }

func qualityID(p provider.Provider) string {
	kind := "key"
	if p.Account != nil {
		kind = "account"
		if p.Account.User == "" {
			return ""
		}
	}
	if p.Account == nil && p.Key == "" {
		return ""
	}
	return qualityHash(p.ID, kind, p.AccountID())
}

func (t qualityTarget) key() string   { return qualityHash(t.ID, t.Model) }
func (t qualityTarget) alias() string { return t.Provider + " · " + t.ID[:8] }

func newQuality(path string, notify func(string)) *qualityGuard {
	g := &qualityGuard{now: time.Now, replays: map[string][]time.Time{}, wake: make(chan struct{}, 1), path: path, notify: notify, recent: map[string]time.Time{}, active: map[*qualityPermit]context.CancelFunc{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && os.Mkdir(path+".initialized", 0700) == nil {
		g.state = qualityState{Schema: 1, Selected: map[string]bool{}, Blocked: map[string]string{}, Records: map[string]qualityRecord{}}
		g.save()
	} else if err != nil || json.Unmarshal(b, &g.state) != nil || g.state.Schema != 1 || g.state.Selected == nil || g.state.Blocked == nil || g.state.Records == nil {
		g.fault()
	} else {
		for i, c := range g.state.Charges {
			if c.Reserved {
				g.state.Charges[i].At = g.now().UTC()
				g.state.Charges[i].Reserved = false
			}
		}
		g.cancelAll()
	}
	if !g.broken {
		if g.state.Hours == 0 && !g.state.Periodic {
			g.state.qualitySchedule = qualitySchedule{Hours: 24, Lead: 10, Limit: 30}
		}
		if !g.state.qualitySchedule.valid() {
			g.fault()
			return g
		}
		if g.state.Retention <= 0 {
			g.state.Retention = 30
		}
		if g.state.Baselines == nil {
			g.state.Baselines = map[string]qualityRecord{}
		}
		if g.state.Generations == nil {
			g.state.Generations = map[string]string{}
		}
		key, err := os.ReadFile(path + ".local")
		if errors.Is(err, os.ErrNotExist) {
			key = []byte(batchID())
			err = steady.WriteFile(path+".local", key, 0600)
		}
		if err != nil || len(key) < 16 {
			g.fault()
			return g
		}
		g.localKey = key
		g.recoverUnfinished()
	}
	return g
}
func (g *qualityGuard) fault() {
	g.broken = true
	g.stopTasks()
	for _, cancel := range g.active {
		cancel()
	}
	g.event("状态库异常，已暂停受保护请求。请检查存储并重启。")
}
func (g *qualityGuard) save() {
	if g.broken {
		return
	}
	b, err := json.Marshal(g.state)
	if err != nil || steady.WriteFile(g.path, b, 0600) != nil {
		g.fault()
	}
}
func (g *qualityGuard) event(msg string) { g.alert(msg, msg) }

func (g *qualityGuard) inventory() []qualityTarget {
	cfg := settings.Shared()
	var out []qualityTarget
	seen := map[string]string{}
	workspaces := map[string][32]byte{}
	for _, l := range provider.Logins("codex") {
		seen[l.User] = l.Seen.UTC().String()
		workspaces[l.User] = l.CodexWorkspaceHash()
	}
	for _, p := range provider.All() {
		if p.IsRemoteMagpie() || p.IsPlugin() || p.Account != nil && p.Account.Agent != "codex" || p.Responses == "" && p.Chat == "" {
			continue
		}
		accounts := listAccounts([]provider.Provider{p}, [][]catalog.Model{modelsListed(p, nil)}, nil, true, nil)
		for _, a := range accounts {
			models, _ := a.Models.([]string)
			for _, m := range models {
				actual := p.OwnModelID(m)
				workspace := workspaces[a.User]
				version := qualityHash(string(workspace[:]), fingerprint.Built, fingerprint.Engine, actual, p.Base(provider.Chat), p.Base(provider.Responses), p.Base(provider.Anthropic), seen[a.User])
				account := a.ID
				if a.User != "" {
					account = strings.ToLower(strings.TrimSpace(a.User))
				}
				choice := cfg.ModelProxies[p.ID+"/"+m]
				if choice == "" {
					choice = p.AccountProxies[account]
					if choice == "" {
						choice = p.Proxy
					}
				}
				if choice == "" || choice == provider.ModelProxyGlobal {
					choice = cfg.Proxy
				}
				addr, resolved := settings.ResolveProxy(choice)
				mac := hmac.New(sha256.New, g.localKey)
				_ = json.NewEncoder(mac).Encode([]any{"strict-v1", fingerprint.Threshold, choice, addr, resolved, os.Getenv("HTTPS_PROXY"), os.Getenv("HTTP_PROXY"), os.Getenv("NO_PROXY")})
				route := hex.EncodeToString(mac.Sum(nil))
				out = append(out, qualityTarget{route: route, workspace: workspace, ID: qualityHash(a.Provider, a.Kind, a.ID), Kind: a.Kind, Provider: a.Provider, Model: m, Actual: actual, On: a.On, Version: version, pin: a.Pin})
			}
		}
	}
	return out
}
func (g *qualityGuard) managed(t qualityTarget) bool {
	return g.state.Enabled && t.On && t.Model == g.state.Model && (g.state.Selected[t.ID] || g.state.All && t.Provider == "codex" && t.Kind == "account")
}
func (g *qualityGuard) refresh() {
	g.scan.Lock()
	defer g.scan.Unlock()
	g.reconcile(g.inventory())
}
func (g *qualityGuard) reconcile(ts []qualityTarget) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.targets = ts
	if g.broken {
		return
	}
	if g.state.Periodic && g.detector != nil {
		select {
		case g.wake <- struct{}{}:
		default:
		}
	}
	changed := false
	keep := map[string]bool{}
	for _, t := range ts {
		if !g.managed(t) {
			continue
		}
		k := t.key()
		keep[k] = true
		old := g.state.Records[k]
		if old.Version == t.Version && old.Expected == g.state.Expected && (old.Route == "" || old.Route == t.route) {
			if old.Route == "" && t.route != "" {
				old.Route = t.route
				g.state.Records[k] = old
				changed = true
			}
			continue
		}
		g.state.Records[k] = qualityRecord{Route: t.route, Version: t.Version, Expected: g.state.Expected, State: "pending", Batch: batchID()}
		changed = true
	}
	for k := range g.state.Records {
		if !keep[k] {
			delete(g.state.Records, k)
			changed = true
		}
	}
	if changed {
		if g.detector != nil {
			g.enqueue("auto", "")
		}
		for a, cancel := range g.active {
			if !g.valid(a) {
				cancel()
			}
		}
		g.save()
	}
}
func (g *qualityGuard) count() int {
	ids := map[string]bool{}
	for _, t := range g.targets {
		if g.managed(t) && g.state.Blocked[t.ID] == "" && g.current(t.key()) {
			ids[t.ID] = true
		}
	}
	return len(ids)
}

func (g *qualityGuard) isolate(t qualityTarget, reason string) {
	g.state.Generations[t.ID] = batchID()
	g.state.Blocked[t.ID] = reason
	g.stopTasks()
	for k, r := range g.state.Records {
		for _, item := range g.targets {
			if item.ID == t.ID && item.key() == k {
				if r.State == "testing" {
					r.ElapsedMS = g.now().Sub(r.Started).Milliseconds()
				}
				r.State = "isolated"
				r.Checked = g.now().UTC()
				r.Reason = reason
				g.state.Records[k] = r
			}
		}
	}
	for a, cancel := range g.active {
		if a.target.ID == t.ID {
			cancel()
		}
	}
	n := g.count()
	g.alert(t.ID+"isolated"+g.state.Records[t.key()].Summary.Prediction+strings.Split(reason, "，")[0], fmt.Sprintf("%s %s，已隔离。剩余合格来源 %d 个。请在面板复检。", t.alias(), reason, n))
	if n == 0 {
		g.event("无合格来源，受保护任务已停止。")
	}
	g.save()
}

type qualityPermit struct {
	start       time.Time
	evidence    qualityEvidence
	replays     int
	marker      string
	guard       *qualityGuard
	target      qualityTarget
	batch       string
	probe, sent bool
	status      int
	reason      string
}
type qualityContext struct{}

func permitOf(ctx context.Context) *qualityPermit {
	a, _ := ctx.Value(qualityContext{}).(*qualityPermit)
	return a
}
func (g *qualityGuard) valid(a *qualityPermit) bool {
	t := a.target
	r := g.state.Records[t.key()]
	return !g.broken && g.managed(t) && r.Batch == a.batch && r.Version == t.Version && r.Route == t.route && r.Expected == g.state.Expected &&
		((a.probe && r.State == "testing") || (!a.probe && g.current(t.key()) && g.state.Blocked[t.ID] == ""))
}
func (g *qualityGuard) bind(ctx context.Context, t qualityTarget, batch string, probe bool) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	a := &qualityPermit{guard: g, target: t, batch: batch, probe: probe}
	a.start = g.now()
	a.evidence = qualityEvidence{Source: t.ID[:8], Batch: batch, Model: t.Model, Actual: t.Actual, Kind: "business", Request: batchID()}
	if probe {
		a.evidence.Kind = "probe"
	}
	g.active[a] = cancel
	return context.WithValue(ctx, qualityContext{}, a), func() {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.active, a)
		a.record()
		if a.marker != "" && !g.broken && os.Remove(a.marker) != nil {
			g.fault()
		}
	}
}

// Select only after Magpie has applied pins, group ordering and key constraints.
func (g *qualityGuard) selectOne(r *http.Request, cs []candidate, requested string) (*http.Request, []candidate, func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.broken && !g.state.Enabled {
		var allowed []candidate
		for _, c := range cs {
			if g.state.Blocked[qualityID(c.p)] == "" {
				allowed = append(allowed, c)
			}
		}
		return r, allowed, func() {}
	}
	for _, c := range cs {
		id := qualityID(c.p)
		for _, t := range g.targets {
			if id != t.ID || requested != "" && requested != t.Actual || c.p.OwnModelID(c.model) != t.Actual || c.capped != nil {
				continue
			}
			batch := g.state.Records[t.key()].Batch
			if !g.valid(&qualityPermit{target: t, batch: batch}) {
				continue
			}
			ctx, end := g.bind(r.Context(), t, batch, false)
			return r.WithContext(ctx), []candidate{c}, end
		}
	}
	g.audit(qualityEvidence{Kind: "refusal", Request: batchID(), Class: "no_eligible_source", Mapped: 403, Verified: false})
	g.event("没有符合范围和预期模型的来源，请检查账号并复检。")
	g.save()
	return r, nil, func() {}
}

func (a *qualityPermit) fail(code int, msg string) {
	g := a.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.status != 0 {
		return
	}
	a.status = code
	a.reason = msg
	if code == 529 {
		reason := "HTTP 529"
		if a.evidence.HTTP != 529 {
			reason = "上游结构化 529"
		}
		g.isolate(a.target, reason)
		if a.probe {
			g.event(fmt.Sprintf("%s · 第 %v 题熔断，批次中断，未判定型号", a.target.alias(), a.evidence.Question))
			g.save()
		}
		return
	}
	g.event(a.target.alias() + " · " + msg)
	g.save()
}
func (a *qualityPermit) failure() (int, string) {
	g := a.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.status != 0 {
		return a.status, a.reason
	}
	if !g.valid(a) {
		return 403, "Quality guard: account paused or configuration changed"
	}
	return 0, ""
}
func (a *qualityPermit) authorize(ctx context.Context, p provider.Provider, model string) bool {
	g := a.guard
	g.refresh()
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.sent {
		a.replays++
	}
	if ctx.Err() != nil || a.sent || !g.valid(a) || qualityID(p) != a.target.ID || model != a.target.Actual {
		return false
	}
	// A durable marker precedes the actual dispatch. If storage fails after
	// a 529, a restart cannot silently return to the last passing snapshot.
	a.marker = filepath.Join(g.path+".initialized", a.target.ID+"."+batchID())
	if steady.WriteFile(a.marker, []byte("in flight"), 0600) != nil {
		g.fault()
		return false
	}
	// Writing the marker may have crossed the eligibility deadline.
	if ctx.Err() != nil || !g.valid(a) || !g.charge(a) {
		return false
	}
	a.sent = true
	return true
}

func qualityNotify(msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch runtime.GOOS {
	case "darwin":
		_ = proc.CommandContext(ctx, "/usr/bin/osascript", "-e", "on run argv", "-e", `display notification (item 1 of argv) with title "Magpie · Codex"`, "-e", "end run", "--", msg).Run()
	case "linux":
		_ = proc.CommandContext(ctx, "notify-send", "--", "Magpie · Codex", msg).Run()
	}
}

func (g *qualityGuard) stopTasks() {
	g.state.StopGeneration = batchID()
	_ = steady.WriteFile(g.path+".stop", []byte(g.state.StopGeneration), 0600)
}

func (g *qualityGuard) recoverUnfinished() {
	dir := g.path + ".initialized"
	entries, err := os.ReadDir(dir)
	if err != nil {
		g.fault()
		return
	}
	for _, entry := range entries {
		id, _, ok := strings.Cut(entry.Name(), ".")
		if !ok || len(id) != 32 || entry.IsDir() {
			g.fault()
			return
		}
		if g.state.Blocked[id] == "" {
			g.state.Blocked[id] = "上次分发中断，需复检"
		}
		for k, r := range g.state.Records {
			if k == qualityHash(id, g.state.Model) {
				r.State = "isolated"
				r.Batch = batchID()
				g.state.Records[k] = r
			}
		}
		g.stopTasks()
		g.state.Incomplete = true
		g.event("上次分发未确认结束，证据不完整，已暂停受影响来源。")
		g.save()
		if g.broken || os.Remove(filepath.Join(dir, entry.Name())) != nil {
			g.fault()
			return
		}
	}
}
