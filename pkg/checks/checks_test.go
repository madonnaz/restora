package checks

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/madonnaz/restora/pkg/engine"
)

type fake func(string) engine.Scalar

func (f fake) Check(_ context.Context, q string) (engine.Scalar, error) { return f(q), nil }
func TestSummary(t *testing.T) {
	n := int64(10)
	high := int64(11)
	f := fake(func(q string) engine.Scalar {
		if strings.HasPrefix(q, "SELECT count") && !strings.Contains(q, `"tenant"."us""ers" LIMIT 10`) {
			t.Fatal(q)
		}
		return engine.Scalar{Integer: &n}
	})
	r := Run(t.Context(), f, []Check{
		{Name: "count", RowCount: &RowCount{Table: `tenant.us"ers`, Min: &n}},
		{Name: "warn", Severity: "Warning", SQL: &SQL{Query: "SELECT 10", Expect: Expectation{Eq: &high}}},
		{Name: "error", SQL: &SQL{Query: "SELECT 10", Expect: Expectation{Gt: &high}}},
		{Name: "ok", SQL: &SQL{Query: "SELECT 10", Expect: Expectation{Lte: &high}}},
	}, Options{})
	if r.Summary.Passed != 2 || r.Summary.Failed != 1 || r.Summary.Warnings != 1 || r.Results[0].Actual != ">= 10" || r.Results[1].Actual != "" {
		t.Fatal(r)
	}
}
func TestFreshnessAndSize(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	f := fake(func(q string) engine.Scalar {
		if strings.Contains(q, "MAX(") {
			stamp := now.Add(-time.Hour).UnixMicro()
			return engine.Scalar{Integer: &stamp}
		}
		n := int64(1 << 30)
		return engine.Scalar{Integer: &n}
	})
	checks := []Check{
		{Name: "recent", DataFreshness: &Freshness{Table: "public.orders", Column: "created_at", RelativeTo: "VerificationTime", MaxAge: "1h"}},
		{Name: "bytes", DatabaseSize: &Size{Min: "1Gi", Max: "2Gi"}},
	}
	r := Run(t.Context(), f, checks, Options{VerificationTime: now})
	if r.Summary.Passed != 2 {
		t.Fatal(r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if Run(ctx, f, checks, Options{}).Summary.Skipped != 2 {
		t.Fatal("cancelled checks must skip")
	}
}

func TestKubernetesQuantityExact(t *testing.T) {
	for in, want := range map[string]int64{"9007199254740993": 9007199254740993, "9223372036854775807": 9223372036854775807, "1.5Gi": 1610612736, "1500m": 2} {
		got, ok := quantity(in)
		if !ok || got == nil || *got != want {
			t.Errorf("%q => %v, want %d", in, got, want)
		}
	}
	for _, v := range []string{"-1", "9223372036854775808", "1GiB", "NaN"} {
		if _, ok := quantity(v); ok {
			t.Errorf("accepted %q", v)
		}
	}
}

func TestFreshnessRejectsFutureAndStaleRows(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	for delta, reason := range map[time.Duration]string{time.Second: "DataInFuture", -time.Hour: "", -time.Hour - time.Microsecond: "DataTooOld"} {
		stamp := now.Add(delta).UnixMicro()
		q := fake(func(string) engine.Scalar { return engine.Scalar{Integer: &stamp} })
		r := Run(t.Context(), q, []Check{{Name: "latest", DataFreshness: &Freshness{Table: "public.orders", Column: "created_at", RelativeTo: "VerificationTime", MaxAge: "1h"}}}, Options{VerificationTime: now})
		if r.Results[0].Reason != reason || r.Results[0].Actual != now.Add(delta).Format(time.RFC3339Nano) {
			t.Fatal(r)
		}
	}
}
