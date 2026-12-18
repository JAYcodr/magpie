package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
)

func qualityFixture(t *testing.T, h http.HandlerFunc) (*Server, *qualityGuard, qualityTarget, qualityTarget) {
	t.Helper()
	fresh(t)
	up := httptest.NewServer(h)
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "guarded", Name: "Guarded", Chat: up.URL + "/v1", Models: []string{"m"}, Routing: provider.Ordered, Key: firstKey, Keys: []provider.KeyAccount{{Key: secondKey}}}); err != nil {
		t.Fatal(err)
	}
	if err := catalog.SaveLive("guarded", up.URL+"/v1", []catalog.Model{{ID: "m"}}); err != nil {
		t.Fatal(err)
	}
	s := New()
	g := newQuality(filepath.Join(t.TempDir(), "state"), nil)
	s.quality = g
	g.state.Enabled = true
	g.state.Model = "m"
	g.state.Expected = "gpt-5.6-sol"
	g.refresh()
	var a, b qualityTarget
	for _, x := range g.targets {
		if x.Provider != "guarded" {
			continue
		}
		if x.pin == "guarded/"+provider.KeyID(firstKey) {
			a = x
		} else {
			b = x
		}
		g.state.Selected[x.ID] = true
	}
	if a.ID == "" || b.ID == "" {
		t.Fatal("missing synthetic keys")
	}
	g.refresh()
	for k, r := range g.state.Records {
		r.State = "passed"
		g.state.Records[k] = r
	}
	g.save()
	return s, g, a, b
}

func TestQualityBreaker(t *testing.T) {
	var calls, other atomic.Int32
	s, g, a, b := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+firstKey {
			calls.Add(1)
			w.WriteHeader(529)
			return
		}
		other.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"529"},"finish_reason":"stop"}]}`)
	})
	ctx, end := g.bind(context.Background(), a, g.state.Records[a.key()].Batch, false)
	defer end()
	if code, _ := keyedPost(t, s, "guarded/m", ""); code != 529 || calls.Load() != 1 || other.Load() != 0 {
		t.Fatalf("expected terminal 529, got %d calls %d / %d", code, calls.Load(), other.Load())
	}
	if ctx.Err() == nil || g.count() != 1 || !strings.Contains(g.state.Events[0], "1 个") {
		t.Fatal("isolation did not cancel or notify")
	}
	s.quality = newQuality(g.path, nil)
	if code, _ := keyedPost(t, s, "guarded/m", a.pin); code == 200 || calls.Load() != 1 {
		t.Fatal("pin bypassed persisted quarantine")
	}
	if code, _ := keyedPost(t, s, "guarded/m", b.pin); code != 200 || other.Load() != 1 || s.quality.count() != 1 {
		t.Fatalf("healthy peer stopped %d", code)
	}
	if err := os.WriteFile(g.path, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	s.quality = newQuality(g.path, nil)
	if code, _ := keyedPost(t, s, "guarded/m", b.pin); code == 200 || other.Load() != 1 {
		t.Fatal("invalid database allowed traffic")
	}
}

func TestQualityStream(t *testing.T) {
	s, g, a, _ := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"safe\"}}]}\n\ndata: {\"type\":\"error\",\"error\":{\"status\":529}}\n\ndata: {\"tool_calls\":\"NEVER_SEND\"}\n\n")
	})
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"guarded/m","stream":true,"messages":[{"role":"user","content":"529"}]}`))
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("Authorization", "Bearer magpie")
	r.Header.Set(AccountHeader, a.pin)
	s.Handler().ServeHTTP(w, r)
	if g.state.Blocked[a.ID] == "" || strings.Contains(w.Body.String(), "NEVER_SEND") || !strings.Contains(w.Body.String(), "529") {
		t.Fatalf("unsafe or silent interruption %d %s", w.Code, w.Body.String())
	}
}

func TestQualityNonIdentityErrors(t *testing.T) {
	for _, status := range []int{401, 429, 504} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			s, g, a, _ := qualityFixture(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
			if code, _ := keyedPost(t, s, "guarded/m", a.pin); code != status || len(g.state.Blocked) > 0 || len(g.state.Events) == 0 {
				t.Fatalf("unexpected %d", code)
			}
		})
	}
}
