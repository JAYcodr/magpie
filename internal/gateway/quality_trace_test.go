package gateway

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
)

func TestQualityInventoryToWire(t *testing.T) {
	fresh(t)
	v := &keyVendor{bad: map[string]bool{secondKey: true}}
	up := httptest.NewServer(v)
	defer up.Close()
	if err := provider.Save(provider.Provider{ID: "trace", Name: "Trace", Chat: up.URL + "/v1", Models: []string{"m"}, Key: firstKey, Keys: []provider.KeyAccount{{Key: secondKey}}}); err != nil {
		t.Fatal(err)
	}
	if err := catalog.SaveLive("trace", up.URL+"/v1", []catalog.Model{{ID: "m"}}); err != nil {
		t.Fatal(err)
	}
	s := New()
	r := httptest.NewRequest("GET", AccountsPath+"?models=1", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("Authorization", "Bearer magpie")
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	var inventory struct{ Data []listedAccount }
	if err := json.Unmarshal(w.Body.Bytes(), &inventory); err != nil {
		t.Fatal(w.Code, err)
	}
	for _, a := range inventory.Data {
		if a.Provider != "trace" || a.ID != provider.KeyID(secondKey) {
			continue
		}
		models, _ := a.Models.([]any)
		if !a.On || a.Kind != "key" || len(models) == 0 || models[0] != "m" {
			t.Fatal("unexpected inventory")
		}
		code, _ := keyedPost(t, s, "trace/m", a.Pin)
		if code != 401 || !slices.Equal(v.seen(), []string{secondKey}) {
			t.Fatalf("status %d, calls %d", code, len(v.seen()))
		}
		return
	}
	t.Fatal("missing key")
}
