package scheduler

import (
	"testing"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
)

func clock(t *testing.T, s string) time.Time {
	t.Helper()
	if s == "" {
		return time.Time{}
	}
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCompute(t *testing.T) {
	for _, tc := range []struct {
		name, zone, expr, since, now, due, next string
		missed                                  bool
	}{
		{"manual", "", "", "2026-01-01T00:00:00Z", "2026-12-01T00:00:00Z", "", "", false},
		{"last-only", "", "* * * * *", "2020-01-01T00:00:00Z", "2026-11-18T02:11:23Z", "2026-11-18T02:11:00Z", "2026-11-18T02:12:00Z", false},
		{"exclusive-cursor", "UTC", "@daily", "2026-01-01T00:00:00Z", "2026-01-01T00:15:00Z", "", "2026-01-02T00:00:00Z", false},
		{"deadline-inclusive", "UTC", "@daily", "2026-01-01T02:00:00Z", "2026-01-02T01:00:00Z", "2026-01-02T00:00:00Z", "2026-01-03T00:00:00Z", false},
		{"late", "UTC", "@daily", "2026-01-01T02:00:00Z", "2026-01-02T01:00:01Z", "2026-01-02T00:00:00Z", "2026-01-03T00:00:00Z", true},
		{"spring-skip", "Europe/Warsaw", "30 2 * * *", "2026-03-29T00:01:00Z", "2026-03-29T04:00:00Z", "", "2026-03-30T00:30:00Z", false},
		{"autumn-first", "Europe/Warsaw", "30 2 * * *", "2026-10-25T00:00:00Z", "2026-10-25T00:30:00Z", "2026-10-25T00:30:00Z", "2026-10-26T01:30:00Z", false},
		{"autumn-no-replay", "Europe/Warsaw", "30 2 * * *", "2026-10-25T00:30:00Z", "2026-10-25T01:30:00Z", "", "2026-10-26T01:30:00Z", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Compute(api.Schedule{Schedule: api.Name(tc.expr)}, tc.zone, clock(t, tc.since), clock(t, tc.now))
			if err != nil || !got.Due.Equal(clock(t, tc.due)) || !got.Next.Equal(clock(t, tc.next)) || got.Missed != tc.missed {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}

func TestRejectInvalid(t *testing.T) {
	for _, tc := range []struct {
		expr api.Name
		zone string
	}{{"@every 2h", ""}, {"0 0 0 * * *", ""}, {"TZ=UTC 0 0 * * *", ""}, {"@weekly", "invalid/zone"}, {"@hourly", "Local"}, {"0 0 30 2 *", ""}} {
		if _, err := Compute(api.Schedule{Schedule: tc.expr}, tc.zone, time.Time{}, time.Now()); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
}
