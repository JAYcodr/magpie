package gateway

import (
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"time"

	_ "github.com/yetone/magpie/internal/sqlitedb"
)

// Only allowlisted metadata enters history. Never persist a wire message or URL.
type qualityEvidence struct {
	RetryLayer, Stage, Disposition                                   string
	Retries, SwitchedSource, SwitchedModel, ClientHTTP, ProxyRetries any
	Time                                                             time.Time
	Source, Batch, Kind, Model, Actual                               string
	Request, Protocol, Class, ErrorCode, Terminal                    string
	Attempt, Question, HTTP, Mapped, BlockedReplays                  any
	Synthetic, Verified, Delivered, ClientRetries, VendorRetries     any
	ElapsedMS                                                        int64
	Result                                                           any
}

func (g *qualityGuard) history() (*sql.DB, error) {
	path := g.path + ".audit"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`PRAGMA journal_mode=WAL; CREATE TABLE IF NOT EXISTS evidence(at INTEGER, source TEXT, batch TEXT, payload TEXT);
 CREATE INDEX IF NOT EXISTS by_time ON evidence(at);
 CREATE INDEX IF NOT EXISTS by_source ON evidence(source,at);
 CREATE INDEX IF NOT EXISTS by_batch ON evidence(batch,at);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (g *qualityGuard) cutoff() int64 {
	return g.now().Add(-24 * time.Hour * time.Duration(g.state.Retention)).UnixNano()
}

func (g *qualityGuard) audit(e qualityEvidence) {
	e.Time = g.now().UTC()
	data, err := json.Marshal(e)
	if err == nil {
		var db *sql.DB
		db, err = g.history()
		if err == nil {
			defer db.Close()
			_, err = db.Exec("INSERT INTO evidence VALUES(?,?,?,?)", e.Time.UnixNano(), e.Source, e.Batch, string(data))
			if err == nil {
				_, err = db.Exec("DELETE FROM evidence WHERE at < ?", g.cutoff())
			}
		}
	}
	if err != nil {
		g.state.Incomplete = true
		g.event("证据不完整，审计写入失败")
		g.save()
	}
}

// Snapshot filters under the guard lock and stream outside it.
func (g *qualityGuard) export(w io.Writer, in qualityAction, cutoff int64) error {
	db, err := g.history()
	if err != nil {
		return err
	}
	defer db.Close()
	query := "SELECT payload FROM evidence WHERE at>=?"
	args := []any{cutoff}
	if in.Source != "" {
		query += " AND source=?"
		args = append(args, in.Source)
	}
	if in.Batch != "" {
		query += " AND batch=?"
		args = append(args, in.Batch)
	}
	if !in.Since.IsZero() {
		query += " AND at>=?"
		args = append(args, in.Since.UnixNano())
	}
	if !in.Until.IsZero() {
		query += " AND at<?"
		args = append(args, in.Until.UnixNano())
	}
	rows, err := db.Query(query+" ORDER BY at,rowid", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err = rows.Scan(&line); err != nil {
			return err
		}
		if _, err = io.WriteString(w, line+"\n"); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (a *qualityPermit) record() {
	g := a.guard
	e := a.evidence
	if !a.sent && a.status == 0 {
		e.Class = "not_dispatched"
	}
	if a.sent {
		e.Attempt = 1
		e.Retries = 0
		e.SwitchedSource = false
		e.SwitchedModel = false
	}
	e.RetryLayer = "gateway"
	e.Disposition = "single_source"
	if !a.sent {
		e.Disposition = "refused"
	}
	if a.replays > 0 {
		e.Disposition = "replay_blocked"
	}
	if a.status == 529 {
		e.Disposition = "isolated"
	}
	if e.Mapped == nil && a.status == 0 && e.Kind == "probe" {
		e.Mapped = e.HTTP
	}
	e.Verified = a.sent
	e.BlockedReplays = a.replays
	e.ElapsedMS = g.now().Sub(a.start).Milliseconds()
	if e.Mapped == nil && a.status != 0 {
		e.Mapped = a.status
	}
	e.Synthetic = e.Mapped == 529 && e.HTTP != 529 && e.ErrorCode != "529"
	g.audit(e)
	if a.replays > 0 {
		now := g.now()
		id := a.target.ID
		var recent []time.Time
		for _, v := range g.replays[id] {
			if now.Sub(v) < 5*time.Minute {
				recent = append(recent, v)
			}
		}
		for i := 0; i < a.replays; i++ {
			recent = append(recent, now)
		}
		g.replays[id] = recent
		if len(recent) >= 2 {
			g.event(a.target.alias() + " · 重试异常，实际重发 0 次，已阻止至少 2 次")
			g.save()
		}
	}
}

// Trim idle profiles even when no new request arrives.
func (g *qualityGuard) trimEvidence() {
	g.mu.Lock()
	cutoff := g.cutoff()
	g.mu.Unlock()
	if _, err := os.Stat(g.path + ".audit"); os.IsNotExist(err) {
		return
	}
	db, err := g.history()
	if err == nil {
		defer db.Close()
		_, err = db.Exec("DELETE FROM evidence WHERE at < ?", cutoff)
	}
	if err != nil {
		g.mu.Lock()
		g.state.Incomplete = true
		g.event("证据不完整，审计清理失败")
		g.save()
		g.mu.Unlock()
	}
}
