// Package observability projects persisted policy status and operation
// transitions into the controller-runtime Prometheus registry.
package observability

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	api "github.com/madonnaz/restora/api/v1alpha1"
)

type collectors struct {
	operations                              *prometheus.CounterVec
	duration, restore                       *prometheus.HistogramVec
	ready, success, verified, checked, size *prometheus.GaugeVec
}

func register(reg prometheus.Registerer) *collectors {
	gauge := func(name, help string) *prometheus.GaugeVec {
		g := prometheus.NewGaugeVec(prometheus.GaugeOpts{Namespace: "restora", Name: name, Help: help}, []string{"namespace", "policy"})
		reg.MustRegister(g)
		return g
	}
	histogram := func(name, help string) *prometheus.HistogramVec {
		h := prometheus.NewHistogramVec(prometheus.HistogramOpts{Namespace: "restora", Name: name, Help: help, Buckets: []float64{1, 5, 15, 30, 60, 120, 300, 600, 900, 1800, 3600, 7200, 14400, 28800}}, []string{"namespace", "policy", "operation"})
		reg.MustRegister(h)
		return h
	}
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "restora", Name: "operations_total", Help: "Terminal operation transitions observed by this operator."}, []string{"namespace", "policy", "operation", "outcome"})
	reg.MustRegister(counter)
	return &collectors{
		operations: counter,
		duration:   histogram("operation_duration_seconds", "Elapsed time across all attempts, excluding the initial queue."),
		restore:    histogram("restore_duration_seconds", "Time spent restoring the artifact in a verification or recovery."),
		success:    gauge("last_successful_backup_timestamp_seconds", "Creation time of the latest successful backup."),
		verified:   gauge("last_verified_backup_timestamp_seconds", "Creation time of the latest verified backup."),
		checked:    gauge("last_verification_success_timestamp_seconds", "Time of the last successful verification."),
		size:       gauge("backup_size_bytes", "Size of the latest successful backup in bytes."),
		ready:      gauge("policy_ready", "One when the current policy is ready, zero otherwise."),
	}
}

var current = register(metrics.Registry)

// Observe reconstructs gauges even when no new operation has completed.
func Observe(p *api.BackupPolicy) { current.observe(p) }

// Forget removes stale policy series when a policy is deleted.
func Forget(namespace, policy string) {
	for _, g := range []*prometheus.GaugeVec{current.ready, current.success, current.verified, current.checked, current.size} {
		g.DeleteLabelValues(namespace, policy)
	}
}

// Completed must be called only after persisting a transition to a terminal phase.
func Completed(o client.Object, s *api.OperationStatus) { current.completed(o, s) }

func (c *collectors) observe(p *api.BackupPolicy) {
	ns, policy := p.Namespace, p.Name
	if !p.DeletionTimestamp.IsZero() {
		Forget(ns, policy)
		return
	}
	s := p.Status
	ready := float64(0)
	if cond := meta.FindStatusCondition(s.Conditions, "Ready"); cond != nil && cond.Status == metav1.ConditionTrue && cond.ObservedGeneration == p.Generation {
		ready = 1
	}
	c.ready.WithLabelValues(ns, policy).Set(ready)
	stamp := func(g *prometheus.GaugeVec, t *metav1.Time) {
		if t.IsZero() {
			g.DeleteLabelValues(ns, policy)
			return
		}
		g.WithLabelValues(ns, policy).Set(float64(t.Unix()))
	}
	var created, verified, checked *metav1.Time
	b := s.LastSuccessfulBackup
	if b != nil && b.SizeBytes > 0 {
		c.size.WithLabelValues(ns, policy).Set(float64(b.SizeBytes))
	} else {
		c.size.DeleteLabelValues(ns, policy)
	}
	if b != nil {
		created = b.CreatedAt
	}
	if v := s.LastVerifiedBackup; v != nil {
		verified = v.CreatedAt
		checked = v.VerifiedAt
	}
	if a := s.LastVerificationAttempt; a != nil && a.Phase == "Succeeded" && !a.CompletedAt.IsZero() && (checked.IsZero() || a.CompletedAt.After(checked.Time)) {
		checked = a.CompletedAt
	}
	// LastModified is the upload time, not necessarily the database snapshot time.
	if p.Spec.Source.ExistingBackups != nil {
		created = nil
		verified = nil
	}
	stamp(c.success, created)
	stamp(c.verified, verified)
	stamp(c.checked, checked)
}

func (c *collectors) completed(o client.Object, s *api.OperationStatus) {
	if s == nil {
		return
	}
	switch s.Phase {
	case "Succeeded", "Failed", "OutcomeUnknown":
	default:
		return
	}
	ns := o.GetNamespace()
	var kind, duration string
	var policy api.Name
	switch op := o.(type) {
	case *api.Backup:
		kind = "backup"
		policy = op.Spec.PolicyRef
	case *api.Verification:
		kind = "verify"
		policy = op.Spec.PolicyRef
		duration = op.Status.RestoreDuration
	case *api.Restore:
		kind = "restore"
		policy = op.Spec.PolicyRef
		duration = op.Status.RestoreDuration
	default:
		return
	}
	if policy == "" {
		policy = api.Name(o.GetLabels()["restora.sh/policy"])
	}
	labels := []string{ns, string(policy), kind}
	c.operations.WithLabelValues(ns, string(policy), kind, s.Phase).Inc()
	if !s.CompletedAt.IsZero() && !s.StartedAt.IsZero() && !s.CompletedAt.Before(s.StartedAt) {
		c.duration.WithLabelValues(labels...).Observe(s.CompletedAt.Sub(s.StartedAt.Time).Seconds())
	}
	if d, err := time.ParseDuration(duration); err == nil && d >= 0 {
		c.restore.WithLabelValues(labels...).Observe(d.Seconds())
	}
}
