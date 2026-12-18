package gateway

import (
	"context"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/fingerprint"
)

func TestQualityDeadline(t *testing.T) {
	_, g, a, b := qualityFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("expired send") })
	now := time.Now().UTC()
	g.now = func() time.Time { return now }
	r := g.state.Records[a.key()]
	r.Checked = now.Add(-24 * time.Hour)
	g.state.Records[a.key()] = r
	if g.state.Periodic || g.count() != 2 {
		t.Fatal("upgrade changed authorization")
	}
	g.state.Periodic = true
	if g.count() != 0 || g.current(b.key()) {
		t.Fatal("expired or undated pass")
	}
	now = now.Add(-time.Hour)
	g = newQuality(g.path, nil)
	g.now = func() time.Time { return now }
	g.refresh()
	if g.count() != 0 {
		t.Fatal("rollback revived stale pass")
	}
}

func TestQualityPeriodicBudget(t *testing.T) {
	if *detectorDir == "" {
		t.Skip("provide -quality-data")
	}
	d, err := fingerprint.Load(*detectorDir)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	s, g, a, b := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 2 {
			w.WriteHeader(529)
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"sample"},"finish_reason":"stop"}]}`))
	})
	now := time.Now().UTC()
	g.now = func() time.Time { return now }
	g.detector = d
	for _, item := range []qualityTarget{a, b} {
		r := g.state.Records[item.key()]
		r.Checked = now.Add(-72 * time.Hour)
		if item.ID == b.ID {
			r.Checked = now.Add(-23 * time.Hour)
		}
		g.state.Records[item.key()] = r
	}
	s.drainQuality(context.Background())
	if calls != 0 {
		t.Fatal("disabled")
	}
	g.state.Periodic = true
	g.state.Limit = 3
	g.state.Charges = []probeCharge{{Periodic: true, At: now.Add(-23 * time.Hour)}}
	s.drainQuality(context.Background())
	if calls != 0 || g.count() != 1 {
		t.Fatal("budget bypass")
	}
	now = now.Add(time.Hour)
	g.refresh()
	g.refresh()
	s.drainQuality(context.Background())
	n, _, next := g.usage()
	if calls != 2 || n != 2 || next.IsZero() || g.state.Blocked[a.ID] == "" {
		t.Fatalf("calls=%d usage=%d events=%v", calls, n, g.state.Events)
	}
	s.drainQuality(context.Background())
	if calls != 2 {
		t.Fatal("repeated")
	}
}

func TestQualityUpgrade(t *testing.T) {
	path := t.TempDir() + "/state"
	if err := os.Mkdir(path+".initialized", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"Schema":1,"Enabled":true,"Selected":{},"Records":{},"Blocked":{"old":"HTTP 529"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	g := newQuality(path, nil)
	if g.broken || g.state.Periodic || len(g.jobs) != 0 || g.state.Blocked["old"] != "HTTP 529" || g.state.Hours != 24 || g.state.Limit != 30 || g.state.Retention != 30 {
		t.Fatal(g.state)
	}
}

func TestQualityRecheckAtDispatch(t *testing.T) {
	s, g, a, _ := qualityFixture(t, func(http.ResponseWriter, *http.Request) { t.Error("expired send") })
	now := time.Now().UTC()
	g.now = func() time.Time { return now }
	g.state.Periodic = true
	r := g.state.Records[a.key()]
	r.Checked = now.Add(-24*time.Hour + time.Second)
	g.state.Records[a.key()] = r
	ctx, end := g.bind(context.Background(), a, r.Batch, false)
	defer end()
	p := permitOf(ctx)
	if !g.valid(p) {
		t.Fatal("not yet due")
	}
	now = now.Add(time.Second)
	if g.valid(p) {
		t.Fatal("still eligible at deadline")
	}
	if code, _ := keyedPost(t, s, "guarded/m", a.pin); code != 403 {
		t.Fatal(code)
	}
}
