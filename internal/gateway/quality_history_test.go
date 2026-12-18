package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

func TestQualityAuditCreated(t *testing.T) {
	s, g, a, _ := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(529) })
	keyedPost(t, s, "guarded/m", a.pin)
	if _, err := os.Stat(g.path + ".audit"); err != nil {
		t.Fatal(err)
	}
}

func TestQualityAuditReplay(t *testing.T) {
	_, g, a, _ := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) {})
	for i := 0; i < 2; i++ {
		ctx, end := g.bind(context.Background(), a, g.state.Records[a.key()].Batch, false)
		p := permitOf(ctx)
		p.sent = true
		if i == 0 {
			p.evidence.HTTP = 503
			if p.authorize(ctx, provider.Provider{}, "m") {
				t.Fatal("replayed")
			}
		} else {
			p.evidence.HTTP = 200
		}
		end()
	}
	g = newQuality(g.path, nil)
	var out bytes.Buffer
	if err := g.export(&out, qualityAction{Source: a.ID[:8]}, g.cutoff()); err != nil {
		t.Fatal(err)
	}
	var first, last qualityEvidence
	dec := json.NewDecoder(&out)
	if dec.Decode(&first) != nil || dec.Decode(&last) != nil || first.Request == last.Request || first.HTTP != float64(503) || first.BlockedReplays != float64(1) || last.HTTP != float64(200) || last.Attempt != float64(1) {
		t.Fatal(first, last)
	}
}

func TestQualityAuditRetention(t *testing.T) {
	g := newQuality(t.TempDir()+"/q", nil)
	now := time.Now()
	g.now = func() time.Time { return now }
	for i := 0; i < 62; i++ {
		g.audit(qualityEvidence{Kind: "probe"})
	}
	var out bytes.Buffer
	if err := g.export(&out, qualityAction{}, g.cutoff()); err != nil || bytes.Count(out.Bytes(), []byte("\n")) != 62 {
		t.Fatal(err, out.Len())
	}
	now = now.Add(31 * 24 * time.Hour)
	g.audit(qualityEvidence{Kind: "business"})
	out.Reset()
	if err := g.export(&out, qualityAction{}, 0); err != nil || bytes.Count(out.Bytes(), []byte("\n")) != 1 {
		t.Fatal(err, out.Len())
	}
}

func TestQualityAuditUnavailable(t *testing.T) {
	s, g, a, _ := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(529) })
	if err := os.Mkdir(g.path+".audit", 0700); err != nil {
		t.Fatal(err)
	}
	keyedPost(t, s, "guarded/m", a.pin)
	if !g.state.Incomplete || newQuality(g.path, nil).state.Blocked[a.ID] == "" {
		t.Fatal("lost quarantine or warning")
	}
}

func TestQualityWireFacts(t *testing.T) {
	for _, tc := range []struct {
		raw, code string
		trip      bool
	}{
		{`{"type":"error","error":{"code":"overloaded_error","message":"529"}}`, "overloaded_error", false},
		{`{"error":{"message":"private@example.invalid","status":529}}`, "529", true},
		{`{"type":"response.output_text.delta","delta":"529"}`, "", false},
	} {
		a := &qualityPermit{}
		a.evidence.HTTP = 200
		if a.inspect([]byte(tc.raw)) != tc.trip || a.evidence.ErrorCode != tc.code || a.evidence.HTTP != 200 {
			t.Error(tc)
		}
	}
}

func TestQualityReplayWindow(t *testing.T) {
	_, g, a, _ := qualityFixture(t, func(http.ResponseWriter, *http.Request) {})
	now := time.Now()
	g.now = func() time.Time { return now }
	reject := func() {
		ctx, end := g.bind(context.Background(), a, g.state.Records[a.key()].Batch, false)
		p := permitOf(ctx)
		p.sent = true
		p.evidence.HTTP = 503
		p.evidence.Mapped = 529
		p.authorize(ctx, provider.Provider{}, "m")
		end()
	}
	reject()
	now = now.Add(5 * time.Minute)
	reject()
	if len(g.state.Events) != 0 {
		t.Fatal("counted outside window")
	}
	reject()
	reject()
	if len(g.state.Events) != 1 || len(g.state.Blocked) != 0 {
		t.Fatal(g.state.Events)
	}
	var out bytes.Buffer
	if err := g.export(&out, qualityAction{}, g.cutoff()); err != nil || bytes.Count(out.Bytes(), []byte(`"Synthetic":true`)) != 4 || bytes.Contains(out.Bytes(), []byte(firstKey)) {
		t.Fatal(err, out.String())
	}
}
