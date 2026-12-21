// Package scheduler computes a single eligible slot from persisted policy cursors.
package scheduler

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/robfig/cron/v3"
)

type Slot struct {
	Due, Next time.Time
	Missed    bool
}

func Duration(v api.Duration, fallback time.Duration) time.Duration {
	d, e := time.ParseDuration(string(v))
	if e != nil || d <= 0 {
		return fallback
	}
	return d
}
func Compute(s api.Schedule, zone string, since, now time.Time) (Slot, error) {
	var out Slot
	if s.Schedule == "" {
		return out, nil
	}
	// Local would make the cursor depend on the timezone of the active replica.
	if zone == "Local" {
		return out, fmt.Errorf("timezone must be an IANA name")
	}
	loc, e := time.LoadLocation(zone)
	if e != nil {
		return out, e
	}
	expr := string(s.Schedule)
	if strings.Contains(expr, "=") || strings.HasPrefix(expr, "@every") {
		return out, fmt.Errorf("invalid schedule")
	}
	c, e := cron.ParseStandard(expr)
	if e != nil {
		return out, e
	}
	now = now.In(loc)
	since = since.In(loc)
	// Skip the second occurrence of the same wall clock minute at fall-back.
	next := func(t time.Time) time.Time {
		for {
			t = c.Next(t)
			if t.IsZero() {
				return t
			}
			_, prev := t.Add(-24 * time.Hour).Zone()
			_, cur := t.Zone()
			if prev <= cur || t.Add(-time.Duration(prev-cur)*time.Second).Format("2006-01-02 15:04") != t.Format("2006-01-02 15:04") {
				return t
			}
		}
	}
	out.Next = next(now).UTC()
	if out.Next.IsZero() {
		return out, fmt.Errorf("schedule has no future date")
	}
	if !since.Before(now) {
		return out, nil
	}
	first := next(since)
	if first.IsZero() || first.After(now) {
		return out, nil
	}
	// Binary search avoids replaying years of minute-by-minute ticks.
	lo, hi := since, now
	for hi.Sub(lo) > time.Minute {
		mid := lo.Add(hi.Sub(lo) / 2)
		n := next(mid)
		if n.IsZero() || n.After(now) {
			hi = mid
		} else {
			lo = mid
		}
	}
	last := next(lo)
	for n := next(last); !n.IsZero() && !n.After(now); n = next(last) {
		last = n
	}
	out.Due = last.UTC()
	out.Missed = now.Sub(last) > Duration(s.StartingDeadline, time.Hour)
	return out, nil
}
