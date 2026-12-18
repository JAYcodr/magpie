package gateway

import (
	"slices"
	"time"
)

type qualitySchedule struct {
	Periodic           bool
	Hours, Lead, Limit int
}

func (p qualitySchedule) valid() bool {
	return p.Hours >= 1 && p.Hours <= 8760 && p.Lead >= 0 && p.Lead < p.Hours*60 && p.Limit >= 3 && p.Limit <= 3000
}

type probeCharge struct {
	Batch    string
	At       time.Time
	Reserved bool
	Periodic bool
}

// Expiry latches across clock corrections and schedule edits.
func (g *qualityGuard) current(k string) bool {
	r := g.state.Records[k]
	if r.State != "passed" {
		return false
	}
	if !g.state.Periodic {
		return true
	}
	now := g.now()
	if !r.Checked.IsZero() && !now.Before(r.Checked) && now.Before(g.deadline(r)) {
		return true
	}
	r.State = "expired"
	r.Reason = "已到期或缺少可信通过时间"
	g.state.Records[k] = r
	if !g.anyCurrent(now) {
		g.event("无合格来源，资格已过期，业务请求暂停。")
	}
	g.save()
	return false
}

func (g *qualityGuard) deadline(r qualityRecord) time.Time {
	return r.Checked.Add(time.Duration(g.state.Hours) * time.Hour)
}

func (g *qualityGuard) usage() (periodic, other int, next time.Time) {
	if !g.state.qualitySchedule.valid() {
		return
	}
	cutoff := g.now().Add(-24 * time.Hour)
	g.state.Charges = slices.DeleteFunc(g.state.Charges, func(c probeCharge) bool { return !c.Reserved && !c.At.After(cutoff) })
	var times []time.Time
	for _, c := range g.state.Charges {
		if c.Periodic {
			times = append(times, c.At)
		} else {
			other++
		}
	}
	if len(times)+3 > g.state.Limit {
		slices.SortFunc(times, time.Time.Compare)
		next = times[len(times)+2-g.state.Limit].Add(24 * time.Hour)
	}
	return len(times), other, next
}

// Only the serial worker claims a due source, after draining explicit work.
func (g *qualityGuard) claim() {
	if !g.state.Periodic || g.detector == nil || g.broken || len(g.jobs) > 0 || g.stop != nil {
		return
	}
	var first qualityTarget
	var due time.Time
	for _, t := range g.targets {
		if !g.managed(t) || g.state.Blocked[t.ID] != "" {
			continue
		}
		k := t.key()
		g.current(k)
		r := g.state.Records[k]
		if r.State != "passed" && r.State != "expired" {
			continue
		}
		d := g.deadline(r)
		if r.State == "expired" {
			if r.Checked.After(g.now()) {
				continue
			}
			d = r.Checked
		}
		if d.After(g.now().Add(time.Duration(g.state.Lead) * time.Minute)) {
			continue
		}
		if first.ID == "" || d.Before(due) {
			first = t
			due = d
		}
	}
	if first.ID == "" || g.broken {
		return
	}
	_, _, next := g.usage()
	if !next.IsZero() {
		return
	}
	g.enqueue("periodic", first.ID)
}

func (g *qualityGuard) settle(batch string) {
	g.state.Charges = slices.DeleteFunc(g.state.Charges, func(c probeCharge) bool { return c.Batch == batch && c.Reserved })
	g.save()
}

func (g *qualityGuard) charge(a *qualityPermit) bool {
	if !a.probe {
		return true
	}
	now := g.now().UTC()
	if g.state.Records[a.target.key()].Trigger == "periodic" {
		if !g.state.Periodic {
			return false
		}
		for i, c := range g.state.Charges {
			if c.Batch == a.batch && c.Reserved {
				g.state.Charges[i].At = now
				g.state.Charges[i].Reserved = false
				g.save()
				return !g.broken
			}
		}
		return false
	}
	g.usage()
	g.state.Charges = append(g.state.Charges, probeCharge{Batch: a.batch, At: now})
	g.save()
	return !g.broken
}

func (g *qualityGuard) anyCurrent(now time.Time) bool {
	for _, t := range g.targets {
		r := g.state.Records[t.key()]
		if g.managed(t) && g.state.Blocked[t.ID] == "" && r.State == "passed" && (!g.state.Periodic || !now.Before(r.Checked) && now.Before(g.deadline(r))) {
			return true
		}
	}
	return false
}
