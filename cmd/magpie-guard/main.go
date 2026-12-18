// Command magpie-guard runs a separate, loopback-only Magpie gateway.
// No service registration, desktop app startup, agent wiring or auto-update.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/fingerprint"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/steady"
)

func main() {
	data := flag.String("data", "", "absolute directory with pinned offline data")
	port := flag.Int("port", 0, "loopback port, 0 for a free port")
	demo := flag.Bool("demo", false, "use a local two-key fake vendor in a new isolated HOME")
	importModel := flag.String("import-model", "", "read Sub2API JSON from stdin and exit")
	flag.Parse()
	home := os.Getenv("HOME")
	if !filepath.IsAbs(home) || os.Getenv("XDG_CONFIG_HOME") != filepath.Join(home, ".config") || os.Getenv("CODEX_HOME") != filepath.Join(home, ".codex") || os.Getenv("MAGPIE_NO_KEYCHAIN") != "1" || appdir.Config() != filepath.Join(home, ".config", "magpie") {
		log.Fatal("use the isolated launcher")
	}
	if _, err := os.Stat(filepath.Join(home, ".guard-only")); err != nil {
		log.Fatal("missing dedicated profile marker")
	}
	root := appdir.Config()
	if err := os.MkdirAll(root, 0700); err != nil {
		log.Fatal(err)
	}
	unlock, ok := filelock.Lock(filepath.Join(root, "quality.lock"), 0)
	if !ok {
		log.Fatal("profile locked")
	}
	defer unlock()
	if *importModel != "" {
		if *demo {
			log.Fatal("demo does not import accounts")
		}
		if err := importExport(os.Stdin, *importModel); err != nil {
			log.Fatal(err)
		}
		return
	}
	d, err := fingerprint.Load(*data)
	if err != nil {
		log.Print("offline detector unavailable")
	}
	if *demo {
		if os.Getenv("MAGPIE_NO_ACCOUNTS") != "1" || d == nil {
			log.Fatal("demo needs isolated offline data")
		}
		defer fake(*data)()
	}
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	key := rand.Text()
	clientKey := rand.Text()
	if err := steady.WriteFile(filepath.Join(root, "client.key"), []byte(clientKey), 0600); err != nil {
		log.Fatal(err)
	}
	host := l.Addr().String()
	handler := gateway.New().QualityHandler(ctx, filepath.Join(root, "quality.json"), host, key, clientKey, d, *demo)
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	fmt.Printf("http://%s/#%s\n", host, key)
	if err := srv.Serve(l); err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func fake(dir string) func() {
	if _, err := os.Stat(provider.Path()); !os.IsNotExist(err) {
		log.Fatal("demo needs an empty profile")
	}
	groups, err := fingerprint.Holdout(dir)
	if err != nil {
		log.Fatal(err)
	}
	samples := groups["gpt-5.6-sol/group-1"]
	var mu sync.Mutex
	keys := []string{rand.Text(), rand.Text()}
	calls := map[string]int{}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		k := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if k != keys[0] && k != keys[1] {
			w.WriteHeader(401)
			return
		}
		calls[k]++
		if k == keys[0] && calls[k] == 2 {
			w.WriteHeader(529)
			return
		}
		answer := samples[(calls[k]-1)%3].Text
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": answer}, "finish_reason": "stop"}}})
	}))
	p := provider.Provider{ID: "demo", Name: "Demo", Chat: up.URL + "/v1", Models: []string{"gpt-5.6-sol"}, Key: keys[0], Keys: []provider.KeyAccount{{Key: keys[1]}}}
	if err := provider.Save(p); err != nil {
		log.Fatal(err)
	}
	if err := catalog.SaveLive(p.ID, p.Chat, []catalog.Model{{ID: p.Models[0]}}); err != nil {
		log.Fatal(err)
	}
	return up.Close
}
