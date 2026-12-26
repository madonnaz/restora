// Package checks evaluates Restora rules against a restored, read-only database.
package checks

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/madonnaz/restora/pkg/engine"
	"github.com/madonnaz/restora/pkg/report"
	"k8s.io/apimachinery/pkg/api/resource"
)

type Check struct {
	Name          string     `json:"name"`
	Severity      string     `json:"severity,omitempty"`
	Timeout       string     `json:"timeout,omitempty"`
	SchemaExists  *Schema    `json:"schemaExists,omitempty"`
	TableExists   *Table     `json:"tableExists,omitempty"`
	ColumnExists  *Column    `json:"columnExists,omitempty"`
	RowCount      *RowCount  `json:"rowCount,omitempty"`
	DataFreshness *Freshness `json:"dataFreshness,omitempty"`
	DatabaseSize  *Size      `json:"databaseSize,omitempty"`
	SQL           *SQL       `json:"sql,omitempty"`
}
type Schema struct {
	Schema string `json:"schema"`
}
type Table struct {
	Table string `json:"table"`
}
type Column struct {
	Table  string `json:"table"`
	Column string `json:"column"`
}
type RowCount struct {
	Table string `json:"table"`
	Min   *int64 `json:"min,omitempty"`
	Max   *int64 `json:"max,omitempty"`
}
type Freshness struct {
	Table      string `json:"table"`
	Column     string `json:"column"`
	RelativeTo string `json:"relativeTo"`
	MaxAge     string `json:"maxAge"`
}
type Size struct {
	Min string `json:"min,omitempty"`
	Max string `json:"max,omitempty"`
}
type SQL struct {
	Query  string      `json:"query"`
	Expect Expectation `json:"expect"`
}
type Expectation struct {
	Bool *bool  `json:"bool,omitempty"`
	Eq   *int64 `json:"eq,omitempty"`
	Ne   *int64 `json:"ne,omitempty"`
	Lt   *int64 `json:"lt,omitempty"`
	Lte  *int64 `json:"lte,omitempty"`
	Gt   *int64 `json:"gt,omitempty"`
	Gte  *int64 `json:"gte,omitempty"`
}
type Options struct {
	Timeout                      time.Duration
	BackupTime, VerificationTime time.Time
}
type Result struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}
type Report struct {
	Summary report.Summary `json:"summary"`
	Results []Result       `json:"results"`
}

type Queryer interface {
	Check(context.Context, string) (engine.Scalar, error)
}

func Run(ctx context.Context, s Queryer, checks []Check, o Options) Report {
	out := Report{Summary: report.Summary{Total: len(checks)}}
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	if o.VerificationTime.IsZero() {
		o.VerificationTime = time.Now().UTC()
	}
	for _, check := range checks {
		r := Result{Name: check.Name}
		timeout := o.Timeout
		if check.Timeout != "" {
			timeout, _ = time.ParseDuration(check.Timeout)
		}
		sub, cancel := context.WithTimeout(ctx, timeout)
		if timeout <= 0 {
			r.Reason = "InvalidCheck"
		} else if sub.Err() == nil {
			r.Reason = evaluate(sub, s, check, o, &r)
		}
		if timeout > 0 && sub.Err() != nil {
			r.Reason = "CheckTimeout"
		}
		cancel()
		switch {
		case ctx.Err() != nil:
			r.Status = "Skipped"
			r.Reason = "DeadlineExceeded"
			out.Summary.Skipped++
		case r.Reason == "":
			r.Status = "Passed"
			out.Summary.Passed++
		case check.Severity == "Warning":
			r.Status = "Warning"
			out.Summary.Warnings++
		default:
			r.Status = "Failed"
			out.Summary.Failed++
		}
		out.Results = append(out.Results, r)
	}
	return out
}

func ident(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }
func literal(v string) string {
	return "E'" + strings.NewReplacer("'", "''", "\\", "\\\\").Replace(v) + "'"
}
func table(v string) string {
	schema, name, ok := strings.Cut(v, ".")
	if !ok || schema == "" || name == "" || strings.Contains(name, ".") {
		return ""
	}
	return ident(schema) + "." + ident(name)
}
func number(n int64) string { return strconv.FormatInt(n, 10) }

func evaluate(ctx context.Context, s Queryer, c Check, o Options, r *Result) string {
	var sql, reason string
	var lo, hi *int64
	var limit int64 = -1
	switch {
	case c.SQL != nil:
		value, err := s.Check(ctx, c.SQL.Query)
		if err != nil {
			return "QueryFailed"
		}
		if !matches(value, c.SQL.Expect) {
			return "UnexpectedResult"
		}
		return ""
	case c.SchemaExists != nil:
		sql = "SELECT EXISTS (SELECT FROM pg_catalog.pg_namespace WHERE nspname=" + literal(c.SchemaExists.Schema) + ")"
		reason = "SchemaNotFound"
	case c.TableExists != nil:
		sql = "SELECT EXISTS (SELECT FROM pg_catalog.pg_class WHERE relkind IN ('r','p','f') AND oid=pg_catalog.to_regclass(" + literal(table(c.TableExists.Table)) + "))"
		reason = "TableNotFound"
	case c.ColumnExists != nil:
		sql = "SELECT EXISTS (SELECT FROM pg_catalog.pg_attribute JOIN pg_catalog.pg_class ON attrelid=pg_class.oid WHERE relkind IN ('r','p','f') AND attrelid=pg_catalog.to_regclass(" + literal(table(c.ColumnExists.Table)) + ") AND attnum>0 AND NOT attisdropped AND attname=" + literal(c.ColumnExists.Column) + ")"
		reason = "ColumnNotFound"
	case c.RowCount != nil:
		rc := c.RowCount
		lo, hi = rc.Min, rc.Max
		if hi != nil {
			if *hi < math.MaxInt64 {
				limit = *hi + 1
			}
		} else if lo != nil {
			limit = *lo
		}
		sql = "SELECT count(*) FROM (SELECT 1 FROM " + table(rc.Table)
		if limit >= 0 {
			sql += " LIMIT " + number(limit)
		}
		sql += ") AS sample"
		reason = "RowCount"
	case c.DatabaseSize != nil:
		var ok bool
		lo, ok = quantity(c.DatabaseSize.Min)
		if !ok {
			return "InvalidCheck"
		}
		hi, ok = quantity(c.DatabaseSize.Max)
		if !ok {
			return "InvalidCheck"
		}
		sql = "SELECT pg_catalog.pg_database_size(current_database())"
		reason = "DatabaseSize"
	case c.DataFreshness != nil:
		f := c.DataFreshness
		ref := o.VerificationTime
		switch f.RelativeTo {
		case "BackupTime":
			ref = o.BackupTime
		case "VerificationTime":
		default:
			return "InvalidCheck"
		}
		if ref.IsZero() {
			return "ReferenceTimeUnknown"
		}
		age, err := time.ParseDuration(f.MaxAge)
		if err != nil || age <= 0 {
			return "InvalidCheck"
		}
		// Read one typed scalar. A lower-bound comparison by itself would
		// accept a clock error or a future sentinel as evidence of freshness.
		sql = "SELECT COALESCE((EXTRACT(EPOCH FROM MAX(" + ident(f.Column) + ")::timestamptz) * 1000000)::bigint, '-9223372036854775808'::bigint) FROM " + table(f.Table)
		value, err := s.Check(ctx, sql)
		if err != nil || value.Integer == nil {
			return "QueryFailed"
		}
		earliest := ref.Add(-age).UTC().Truncate(time.Microsecond)
		r.Expected = ">= " + earliest.Format(time.RFC3339Nano) + " and <= " + o.VerificationTime.UTC().Format(time.RFC3339Nano)
		if *value.Integer == math.MinInt64 {
			r.Actual = "No timestamp"
			return "DataTooOld"
		}
		last := time.UnixMicro(*value.Integer).UTC()
		r.Actual = last.Format(time.RFC3339Nano)
		if last.After(o.VerificationTime) {
			return "DataInFuture"
		}
		if last.Before(earliest) {
			return "DataTooOld"
		}
		return ""
	default:
		return "InvalidCheck"
	}
	value, err := s.Check(ctx, sql)
	if err != nil {
		return "QueryFailed"
	}
	if c.RowCount == nil && c.DatabaseSize == nil {
		if value.Boolean != nil && *value.Boolean {
			return ""
		}
		return reason
	}
	if value.Integer == nil || lo == nil && hi == nil || lo != nil && *lo < 0 || hi != nil && *hi < 0 || lo != nil && hi != nil && *lo > *hi {
		return "InvalidCheck"
	}
	n := *value.Integer
	r.Actual = number(n)
	if limit >= 0 && n == limit {
		r.Actual = ">= " + number(limit)
	}
	if lo != nil {
		r.Expected = ">= " + number(*lo)
	}
	if hi != nil {
		r.Expected = strings.TrimSpace(r.Expected + " <= " + number(*hi))
	}
	if lo != nil && n < *lo {
		return reason + "BelowThreshold"
	}
	if hi != nil && n > *hi {
		return reason + "AboveThreshold"
	}
	return ""
}

func matches(v engine.Scalar, e Expectation) bool {
	count := 0
	ok := false
	if e.Bool != nil {
		count++
		ok = v.Boolean != nil && *v.Boolean == *e.Bool
	}
	for i, n := range []*int64{e.Eq, e.Ne, e.Gt, e.Gte, e.Lt, e.Lte} {
		if n == nil {
			continue
		}
		count++
		if v.Integer == nil {
			return false
		}
		x := *v.Integer
		ok = []bool{x == *n, x != *n, x > *n, x >= *n, x < *n, x <= *n}[i]
	}
	return count == 1 && ok
}

func quantity(v string) (*int64, bool) {
	if v == "" {
		return nil, true
	}
	q, err := resource.ParseQuantity(v)
	if err != nil || q.Sign() < 0 || q.CmpInt64(math.MaxInt64) > 0 {
		return nil, false
	}
	bytes := q.Value()
	if bytes < 0 {
		return nil, false
	}
	return &bytes, true
}

type Stats struct {
	Schemas           int64 `json:"schemas"`
	Tables            int64 `json:"tables"`
	Views             int64 `json:"views"`
	Indexes           int64 `json:"indexes"`
	Sequences         int64 `json:"sequences"`
	DatabaseSizeBytes int64 `json:"databaseSizeBytes"`
}

func Statistics(ctx context.Context, s Queryer) (Stats, error) {
	var stats Stats
	for _, item := range []struct {
		dst  *int64
		kind string
	}{{&stats.Schemas, ""}, {&stats.Tables, "r,p,f"}, {&stats.Views, "v,m"}, {&stats.Indexes, "i,I"}, {&stats.Sequences, "S"}, {&stats.DatabaseSizeBytes, "size"}} {
		q := "SELECT count(*) FROM pg_catalog.pg_namespace n WHERE nspname !~ '^pg_' AND nspname<>'information_schema'"
		if item.kind == "size" {
			q = "SELECT pg_catalog.pg_database_size(current_database())"
		} else if item.kind != "" {
			q = fmt.Sprintf("SELECT count(*) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname !~ '^pg_' AND n.nspname<>'information_schema' AND c.relkind IN ('%s')", strings.ReplaceAll(item.kind, ",", "','"))
		}
		v, err := s.Check(ctx, q)
		if err != nil || v.Integer == nil {
			return Stats{}, fmt.Errorf("StatisticsFailed")
		}
		*item.dst = *v.Integer
	}
	return stats, nil
}
