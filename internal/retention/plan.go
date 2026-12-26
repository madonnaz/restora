// Package retention builds a deterministic plan without side effects.
package retention

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type Copy struct {
	UID                               string
	Created                           time.Time
	Bytes                             int64
	Verified, Current, Active, Pinned bool
	PinnedUntil                       string
}
type Plan struct {
	Status  api.RetentionStatus
	Reasons map[string][]string
	Delete  []string
}

func Build(r api.Retention, copies []Copy, now time.Time, loc *time.Location, failed bool) (Plan, error) {
	st := api.RetentionStatus{DryRun: r.DryRun == nil || *r.DryRun, CalculatedAt: metav1.NewTime(now), TotalBackups: int64(len(copies)), RetainedByRule: map[string]int64{}}
	p := Plan{Reasons: map[string][]string{}}
	if r.Enabled == nil || !*r.Enabled {
		return p, nil
	}
	if loc == nil || now.IsZero() {
		return p, fmt.Errorf("missing retention clock or timezone")
	}
	if min(r.KeepLast, r.Daily, r.Weekly, r.Monthly, r.Yearly) < 0 || r.KeepLastVerified != nil && *r.KeepLastVerified < 0 || r.MaxDeletesPerRun != nil && *r.MaxDeletesPerRun <= 0 {
		return p, fmt.Errorf("invalid retention limit")
	}
	if r.KeepLast == 0 && r.KeepWithin == "" && r.Daily == 0 && r.Weekly == 0 && r.Monthly == 0 && r.Yearly == 0 {
		return p, fmt.Errorf("no retention rule")
	}
	list := append([]Copy(nil), copies...)
	sort.Slice(list, func(i, j int) bool {
		if list[i].Created.Equal(list[j].Created) {
			return list[i].UID > list[j].UID
		}
		return list[i].Created.After(list[j].Created)
	})
	mark := func(c Copy, rule string) {
		p.Reasons[c.UID] = append(p.Reasons[c.UID], rule)
		st.RetainedByRule[rule]++
	}
	var within time.Duration
	if raw := r.KeepWithin; raw != "" {
		if days, ok := strings.CutSuffix(raw, "d"); ok {
			n, err := strconv.ParseUint(days, 10, 64)
			if err != nil || n == 0 || n > uint64(math.MaxInt64/(24*time.Hour)) {
				return p, fmt.Errorf("invalid day interval")
			}
			within = time.Duration(n) * 24 * time.Hour
		} else {
			d, err := time.ParseDuration(raw)
			if err != nil || d <= 0 {
				return p, fmt.Errorf("invalid interval")
			}
			within = d
		}
	}
	verified := 1
	if r.KeepLastVerified != nil {
		verified = int(*r.KeepLastVerified)
	}
	current := verified
	seen := map[string]bool{}
	for i, c := range list {
		if c.UID == "" || seen[c.UID] || c.Created.IsZero() || c.Bytes < 0 {
			return p, fmt.Errorf("ambiguous identity")
		}
		seen[c.UID] = true
		protected := false
		if i == 0 {
			mark(c, "latest")
			protected = true
		}
		if c.Active {
			mark(c, "active")
			protected = true
		}
		until, e := time.Parse(time.RFC3339, c.PinnedUntil)
		if c.Pinned || c.PinnedUntil != "" && (e != nil || until.After(now)) {
			mark(c, "pinned")
			protected = true
		}
		// Keep the union of historical and current passes. A newer
		// historical pass must never displace the last usable copy.
		if verified > 0 && c.Verified || current > 0 && c.Current {
			mark(c, "keepLastVerified")
			if verified > 0 && c.Verified {
				verified--
			}
			if current > 0 && c.Current {
				current--
			}
			protected = true
		}
		if protected {
			st.ProtectedBackups++
		}
		if i < int(r.KeepLast) {
			mark(c, "keepLast")
		}
		if within > 0 && now.Sub(c.Created) < within {
			mark(c, "keepWithin")
		}
	}
	for _, rule := range []struct {
		name string
		n    api.Count
	}{{"daily", r.Daily}, {"weekly", r.Weekly}, {"monthly", r.Monthly}, {"yearly", r.Yearly}} {
		if rule.n == 0 {
			continue
		}
		periods := map[string]Copy{}
		for _, c := range list {
			t := c.Created.In(loc)
			key := t.Format("2006-01-02")
			switch rule.name {
			case "weekly":
				y, w := t.ISOWeek()
				key = fmt.Sprintf("%d-%d", y, w)
			case "monthly":
				key = t.Format("2006-01")
			case "yearly":
				key = t.Format("2006")
			}
			old, ok := periods[key]
			if (!ok && len(periods) < int(rule.n)) || (ok && !old.Verified && c.Verified) {
				periods[key] = c
			}
		}
		for _, c := range periods {
			mark(c, rule.name)
		}
	}
	limit := 10
	if r.MaxDeletesPerRun != nil {
		limit = int(*r.MaxDeletesPerRun)
	}
	if failed && (r.SuspendOnVerificationFailure == nil || *r.SuspendOnVerificationFailure) {
		limit = 0
	}
	for i := len(list) - 1; i >= 0; i-- {
		c := list[i]
		if len(p.Reasons[c.UID]) != 0 {
			st.RetainedBackups++
			continue
		}
		st.DeletionCandidates++
		if c.Bytes > math.MaxInt64-st.ReclaimableBytes {
			return Plan{}, fmt.Errorf("reclaimable bytes overflow")
		}
		st.ReclaimableBytes += c.Bytes
		if int(st.PlannedDeletes) < limit {
			st.PlannedDeletes++
			if !st.DryRun {
				p.Delete = append(p.Delete, c.UID)
			}
		}
	}
	p.Status = st
	return p, nil
}
