package fingerprint

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	lm "github.com/Ikaleio/dubias/sdk/go"
)

// Holdout returns public, fixed replies for offline verification and the
// loopback demo only. These are never fed into live detection.
func Holdout(dir string) (map[string][]lm.Output, error) {
	b, err := os.ReadFile(filepath.Join(dir, "samples.jsonl"))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != "8f7a45d9eec4506657eec62729df32055f7926268ed589804d55e7cd46aaa9a3" {
		return nil, errors.New("invalid holdout")
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	groups := map[string][]lm.Output{}
	for d.More() {
		var r struct {
			Model, Status string
			Group         string `json:"group_id"`
			lm.Output
		}
		if err := d.Decode(&r); err != nil {
			return nil, err
		}
		if r.Status == "accepted" {
			k := r.Model + "/" + r.Group
			groups[k] = append(groups[k], r.Output)
		}
	}
	return groups, nil
}
