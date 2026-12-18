package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/provider"
)

// importExport supports Sub2API OAuth exports only. Re-encode an allowlist,
// so the refresh token and original profile settings never reach the store.
func importExport(input io.Reader, model string) error {
	var data struct {
		Accounts []struct {
			Platform, Type string
			Credentials    struct {
				ID        string `json:"id_token"`
				Access    string `json:"access_token"`
				Workspace string `json:"chatgpt_account_id"`
			}
		}
	}
	if model == "" || strings.ContainsAny(model, "/ \t\r\n") || json.NewDecoder(io.LimitReader(input, 16<<20)).Decode(&data) != nil || len(data.Accounts) == 0 {
		return errors.New("expected a model and a Sub2API JSON export")
	}
	var files []string
	for _, record := range data.Accounts {
		c := record.Credentials
		if record.Platform != "openai" || record.Type != "oauth" || c.ID == "" || c.Access == "" || c.Workspace == "" {
			return errors.New("unsupported account or missing identity")
		}
		b, err := json.Marshal(map[string]string{"type": "codex", "id_token": c.ID, "access_token": c.Access, "account_id": c.Workspace})
		if err != nil {
			return err
		}
		files = append(files, string(b))
	}
	rows, err := provider.ImportCodexAccessOnly(context.Background(), files)
	if err != nil {
		return errors.New("offline import failed")
	}
	accepted := 0
	for _, row := range rows {
		if row.Status != "failed" {
			accepted++
		}
	}
	fmt.Printf("Processed %d of %d accounts without refresh.\n", accepted, len(rows))
	if accepted == 0 {
		return errors.New("no usable access tokens")
	}
	// The user supplies the requested model explicitly. A clean isolated
	// profile has no model cache. Keep previously listed models intact.
	ms, _ := catalog.LiveAll("codex")
	for _, m := range ms {
		if m.ID == model {
			return nil
		}
	}
	return catalog.SaveLive("codex", provider.CodexBase, append(ms, catalog.Model{ID: model}))
}
