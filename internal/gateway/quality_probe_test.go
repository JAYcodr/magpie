package gateway

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/fingerprint"
	"github.com/yetone/magpie/internal/provider"
)

var detectorDir = flag.String("quality-data", "", "pinned local detector and holdout directory")

func TestQualityAutomatic(t *testing.T) {
	if *detectorDir == "" {
		t.Skip("run with -quality-data")
	}
	d, err := fingerprint.Load(*detectorDir)
	if err != nil {
		t.Fatal(err)
	}
	samples, err := fingerprint.Holdout(*detectorDir)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	calls := map[string]int{}
	failAt := 0
	model := "gpt-5.6-sol"
	s, g, a, b := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		k := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		calls[k]++
		var v struct {
			Messages []struct{ Role, Content string }
			Tools    any
		}
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil || len(v.Messages) != 1 || v.Messages[0].Role != "user" || v.Tools != nil || v.Messages[0].Content == "" {
			t.Error("unexpected probe context")
		}
		if calls[k] == failAt {
			w.WriteHeader(529)
			return
		}
		answer := samples[model+"/group-1"][(calls[k]-1)%3].Text
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": answer}, "finish_reason": "stop"}}})
	})
	g.detector = d
	g.state.Selected[b.ID] = false
	g.refresh()
	run := func(action, id string) {
		g.mu.Lock()
		g.enqueue(action, id)
		g.mu.Unlock()
		s.drainQuality(context.Background())
	}
	check := func(n, m int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if calls[firstKey] != n || calls[secondKey] != m {
			t.Fatalf("calls %d/%d expected %d/%d events %v", calls[firstKey], calls[secondKey], n, m, g.state.Events)
		}
	}
	run("selected", "")
	check(3, 0)
	if g.count() != 1 {
		t.Fatal(g.state.Events)
	}
	g.state.Selected[b.ID] = true
	g.refresh()
	g.refresh()
	s.drainQuality(context.Background())
	check(3, 3)
	run("all", "")
	check(6, 6)
	if g.count() != 2 {
		t.Fatal(g.state.Events)
	}
	mu.Lock()
	failAt = 8
	mu.Unlock()
	run("recheck", a.ID)
	check(8, 6)
	if g.state.Blocked[a.ID] == "" || g.count() != 1 {
		t.Fatal("second probe did not isolate")
	}
	run("recheck", a.ID)
	check(11, 6)
	r := g.state.Records[a.key()]
	if r.State != "restore" || g.count() != 1 || g.restore(a.ID, "stale") || !g.restore(a.ID, r.Batch) || g.count() != 2 {
		t.Fatal(g.state.Events)
	}
	mu.Lock()
	model = fingerprint.Luna
	mu.Unlock()
	run("recheck", a.ID)
	check(14, 6)
	if !strings.Contains(g.state.Blocked[a.ID], fingerprint.Luna) {
		t.Fatal(g.state.Events)
	}
	mu.Lock()
	model = "gpt-5.6-sol"
	mu.Unlock()
	run("recheck", a.ID)
	r = g.state.Records[a.key()]
	a.On = false
	g.reconcile([]qualityTarget{a, b})
	if g.restore(a.ID, r.Batch) || g.state.Blocked[a.ID] == "" {
		t.Fatal("restored disabled account")
	}
}

func TestQualityNewCodex(t *testing.T) {
	g := newQuality(t.TempDir()+"/guard", nil)
	g.state.All = true
	g.state.Enabled = true
	g.state.Model = "m"
	g.state.Expected = "gpt-5.6-sol"
	c := qualityTarget{Provider: "codex", Kind: "account", ID: "synthetic", On: true, Model: "m", Version: "v1"}
	g.reconcile([]qualityTarget{c})
	old := g.state.Records[c.key()]
	g.reconcile([]qualityTarget{c})
	if old.Batch == "" || g.state.Records[c.key()].Batch != old.Batch || g.count() != 0 {
		t.Fatal("unstable batch")
	}
	c.Version = "v2"
	g.reconcile([]qualityTarget{c})
	g.finish(qualityJob{c, old.Batch}, fingerprint.Summary{}, "")
	if g.state.Records[c.key()].Batch == old.Batch || g.count() != 0 {
		t.Fatal("stale batch")
	}
}

func TestQualityCodexResponses(t *testing.T) {
	if *detectorDir == "" {
		t.Skip("provide -quality-data")
	}
	d, err := fingerprint.Load(*detectorDir)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := fingerprint.Holdout(*detectorDir)
	if err != nil {
		t.Fatal(err)
	}
	codexSignedIn(t, "synthetic-spare")
	var mu sync.Mutex
	calls := map[string]int{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		k := r.Header.Get("chatgpt-account-id")
		if r.URL.Path != "/backend-api/codex/responses" || k == "" || r.Header.Get(AccountHeader) != "" {
			t.Error("invalid upstream routing")
		}
		answer := groups["gpt-5.5/group-1"][calls[k]%3].Text
		calls[k]++
		w.Header().Set("Content-Type", "text/event-stream")
		b, _ := json.Marshal(map[string]string{"type": "response.output_text.delta", "delta": answer})
		fmt.Fprintf(w, "data: %s\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n", b)
	}))
	defer up.Close()
	old := provider.CodexBase
	provider.CodexBase = up.URL + "/backend-api/codex"
	defer func() { provider.CodexBase = old }()
	if err := catalog.SaveLive("codex", provider.CodexBase, []catalog.Model{{ID: "gpt-5.5"}}); err != nil {
		t.Fatal(err)
	}
	s := New()
	g := newQuality(t.TempDir()+"/q", nil)
	s.quality = g
	g.detector = d
	g.state.All = true
	g.state.Enabled = true
	g.state.Model = "gpt-5.5"
	g.state.Expected = "gpt-5.5"
	g.refresh()
	g.refresh()
	s.drainQuality(context.Background())
	now := time.Now().UTC()
	g.now = func() time.Time { return now }
	g.state.Periodic = true
	now = now.Add(23*time.Hour + 49*time.Minute)
	s.drainQuality(context.Background())
	mu.Lock()
	if calls["acct-1"] != 3 || calls["acct-2"] != 3 {
		t.Error("early dispatch")
	}
	mu.Unlock()
	now = now.Add(time.Minute)
	g.refresh()
	g.refresh()
	s.drainQuality(context.Background())
	s.drainQuality(context.Background())
	mu.Lock()
	defer mu.Unlock()
	if calls["acct-1"] != 6 || calls["acct-2"] != 6 || g.count() != 2 {
		t.Fatalf("calls %d/%d, accepted %d events %v", calls["acct-1"], calls["acct-2"], g.count(), g.state.Events)
	}
}
