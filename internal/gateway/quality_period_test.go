package gateway

import (
	"context"
	"net/http"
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
