package retention

import (
	"fmt"
	"k8s.io/utils/ptr"
	"slices"
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
)

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func copyAt(name string, hours int) Copy {
	return Copy{UID: name, Created: now.Add(-time.Duration(hours) * time.Hour), Bytes: 100}
}
func TestIndependentProtection(t *testing.T) {
	rows := []Copy{copyAt("recent", 0), copyAt("active", 1), copyAt("pinned", 2), copyAt("bad", 3), copyAt("until", 4), copyAt("verified", 5), copyAt("expired", 6), copyAt("old", 7)}
	rows[1].Active = true
	rows[2].Pinned = true
	rows[3].PinnedUntil = "bad-date"
	rows[4].PinnedUntil = now.Add(time.Hour).Format(time.RFC3339)
	rows[5].Verified = true
	rows[6].PinnedUntil = now.Format(time.RFC3339)
	plan, err := Build(api.Retention{Enabled: ptr.To(true), DryRun: ptr.To(false), KeepLast: 1}, rows, now, time.UTC, false)
	if err != nil || plan.Status.ProtectedBackups != 6 || plan.Status.ReclaimableBytes != 200 || !slices.Equal(plan.Delete, []string{"old", "expired"}) {
		t.Fatal(plan, err)
	}
}
func TestGFS(t *testing.T) {
	rows := []Copy{copyAt("today", 0), copyAt("previous", 24*5), copyAt("better", 24*5+2), copyAt("earlier", 24*5+3), copyAt("year", 24*365)}
	rows[2].Verified = true
	rows[3].Verified = true
	zero := api.Count(0)
	r := api.Retention{Enabled: ptr.To(true), DryRun: ptr.To(false), Daily: 2, Yearly: 2, KeepLastVerified: &zero}
	plan, err := Build(r, rows, now, time.UTC, false)
	if err != nil || !slices.Equal(plan.Delete, []string{"earlier", "previous"}) || !slices.Contains(plan.Reasons["better"], "daily") || !slices.Contains(plan.Reasons["year"], "yearly") {
		t.Fatal(plan, err)
	}
}
func TestKeepWithinAndLimits(t *testing.T) {
	var rows []Copy
	for i := range 49 {
		rows = append(rows, copyAt(fmt.Sprint(i), i))
	}
	for _, tc := range []struct {
		dry, failed      bool
		planned, deleted int
	}{{true, false, 10, 0}, {false, false, 10, 10}, {false, true, 0, 0}} {
		plan, err := Build(api.Retention{KeepWithin: "1d", Enabled: ptr.To(true), DryRun: &tc.dry}, rows, now, time.UTC, tc.failed)
		if err != nil || plan.Status.DeletionCandidates != 25 || plan.Status.PlannedDeletes != int64(tc.planned) || len(plan.Delete) != tc.deleted {
			t.Fatal(plan, err)
		}
		if tc.deleted > 0 && plan.Delete[0] != "48" {
			t.Fatal("oldest must be first")
		}
	}
}
func TestFailClosed(t *testing.T) {
	for _, r := range []api.Retention{{}, {KeepLast: -1}, {KeepWithin: "0d"}, {KeepWithin: "1.5d"}, {KeepWithin: "2000000d"}} {
		r.Enabled = ptr.To(true)
		if p, err := Build(r, []Copy{copyAt("latest", 0), copyAt("old", 200)}, now, time.UTC, false); err == nil || len(p.Delete) > 0 {
			t.Errorf("accepted %+v", r)
		}
	}
	if _, err := Build(api.Retention{Enabled: ptr.To(true), DryRun: ptr.To(false), KeepLast: 1}, []Copy{copyAt("a", 0), copyAt("a", 1)}, now, time.UTC, false); err == nil {
		t.Fatal("duplicate UID")
	}
}

func TestDeletionRequiresExplicitConsent(t *testing.T) {
	for _, r := range []api.Retention{
		{KeepLast: 1}, {KeepLast: 1, DryRun: ptr.To(false)},
		{KeepLast: 1, Enabled: ptr.To(false), DryRun: ptr.To(false)},
		{KeepLast: 1, Enabled: ptr.To(true)},
	} {
		p, err := Build(r, []Copy{copyAt("new", 0), copyAt("old", 24)}, now, time.UTC, false)
		if err != nil || len(p.Delete) != 0 {
			t.Fatal(r, p, err)
		}
	}
}

func TestKeepLastVerifiedIndependentBudgets(t *testing.T) {
	rows := []Copy{copyAt("new", 0), copyAt("overlap", 1), copyAt("older", 2), copyAt("oldest", 3)}
	for i := range rows {
		rows[i].Verified = true
		rows[i].Current = i > 0
	}
	r := api.Retention{Enabled: ptr.To(true), DryRun: ptr.To(false), KeepLast: 1, KeepLastVerified: ptr.To(api.Count(2))}
	plan, err := Build(r, rows, now, time.UTC, false)
	if err != nil || !slices.Equal(plan.Delete, []string{"oldest"}) || plan.Status.RetainedByRule["keepLastVerified"] != 3 {
		t.Fatal(plan, err)
	}
}
