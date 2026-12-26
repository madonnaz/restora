package clustercli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/controller"
	"github.com/madonnaz/restora/internal/readiness"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type verdict struct {
	Policy          string   `json:"policy"`
	Status          string   `json:"status"`
	Attempt         string   `json:"attempt,omitempty"`
	Copy            string   `json:"copy,omitempty"`
	Reasons         []string `json:"reasons"`
	SnapshotAge     string   `json:"snapshotAge,omitempty"`
	ObjectAge       string   `json:"objectAge,omitempty"`
	VerificationAge string   `json:"verificationAge,omitempty"`
	RestoreDuration string   `json:"restoreDuration,omitempty"`
	VersionID       string   `json:"versionId,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

func (g *verdict) reject(reason string) {
	g.Status = "FAIL"
	for _, r := range g.Reasons {
		if r == reason {
			return
		}
	}
	g.Reasons = append(g.Reasons, reason)
}

// Only associate unresolved manual requests with an existing backup of the
// same incarnation. No resolved evidence is inferred from names.
func verificationList(ctx context.Context, c client.Reader, namespace string) ([]api.Verification, error) {
	var list api.VerificationList
	if err := c.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range list.Items {
		v := &list.Items[i]
		if v.Status.PolicyUID != "" || v.Status.Phase != "" || v.Spec.BackupRef == "" || v.Labels["restora.sh/policy-uid"] != "" {
			continue
		}
		var b api.Backup
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: string(v.Spec.BackupRef)}, &b); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return nil, err
		}
		if !v.CreationTimestamp.Before(&b.CreationTimestamp) && (v.Labels["restora.sh/backup-uid"] == "" || v.Labels["restora.sh/backup-uid"] == string(b.UID)) {
			v.Status.PolicyUID = b.Status.PolicyUID
		}
	}
	return list.Items, nil
}

func policyStorage(ctx context.Context, c client.Reader, p *api.BackupPolicy) (*api.BackupStorage, error) {
	if p.Spec.Storage.Ref == "" {
		return nil, nil
	}
	var storage api.BackupStorage
	err := c.Get(ctx, client.ObjectKey{Namespace: p.Namespace, Name: string(p.Spec.Storage.Ref)}, &storage)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	return &storage, err
}

func records(p *api.BackupPolicy, list []api.Verification) []api.Verification {
	var runs []api.Verification
	for i := range list {
		v := &list[i]
		uid := v.Status.PolicyUID
		if uid == "" && v.Status.Phase == "" {
			uid = v.Labels["restora.sh/policy-uid"]
			// A newly submitted manual request may not have been reconciled yet.
			if uid == "" && string(v.Spec.PolicyRef) == p.Name && !v.CreationTimestamp.Before(&p.CreationTimestamp) {
				uid = string(p.UID)
			}
		}
		if uid == string(p.UID) && p.UID != "" {
			runs = append(runs, *v)
		}
	}
	controller.OrderResults(runs)
	return runs
}
func evaluate(p *api.BackupPolicy, vs []api.Verification, now time.Time, storage *api.BackupStorage) verdict {
	g := verdict{Policy: p.Name, Status: "PASS", Reasons: []string{}}
	if !p.DeletionTimestamp.IsZero() {
		g.reject("PolicyDeleting")
	}
	if p.Spec.Storage.Ref != "" {
		if storage == nil {
			g.reject("StorageNotFound")
		} else if !storage.DeletionTimestamp.IsZero() {
			g.reject("StorageDeleting")
		} else if cond := meta.FindStatusCondition(storage.Status.Conditions, "Ready"); cond == nil || cond.ObservedGeneration != storage.Generation || storage.Status.ObservedGeneration != storage.Generation || cond.Status == m.ConditionUnknown {
			g.reject("StorageReadinessUnknown")
		} else if cond.Status != m.ConditionTrue {
			g.reject("StorageUnavailable")
		}
	}
	cfg := p.Spec.Verification
	if cfg == nil || !cfg.Enabled {
		g.reject("VerificationDisabled")
		return g
	}
	if p.Spec.Suspend {
		g.reject("Suspended")
	}
	if p.Status.ObservedGeneration != p.Generation {
		g.reject("PolicyOutdated")
	}
	digest := controller.RulesDigest(p, storage)
	if len(vs) == 0 {
		g.reject("NoVerification")
		return g
	}
	latest := vs[0]
	g.Attempt = latest.Name
	for i := range vs {
		switch vs[i].Status.Phase {
		case "Failed", "Succeeded":
		default:
			g.reject("VerificationPending")
		}
	}
	if latest.Status.Phase == "Failed" {
		g.reject("LatestAttemptFailed")
		if cond := meta.FindStatusCondition(latest.Status.Conditions, "Succeeded"); cond != nil && cond.Reason != "" {
			g.reject(cond.Reason)
		}
	}
	if latest.Status.Phase == "Succeeded" && (latest.Status.CompletedAt.IsZero() || latest.Status.CompletedAt.After(now)) {
		g.reject("InvalidVerificationTime")
	}
	if latest.Status.Phase == "Succeeded" && latest.Status.RulesDigest != digest {
		g.reject("ChecksChanged")
	}
	if cfg.Anomalies != nil && cfg.Anomalies.Enabled && latest.Status.RulesDigest == digest {
		g.Warnings = readiness.Anomalies(vs)
	}
	b := p.Status.LastVerifiedBackup
	selected := controller.VerifiedRun(vs, b, string(p.UID), digest)
	if selected == nil || !selected.DeletionTimestamp.IsZero() || b.Artifact.URI == "" {
		g.reject("NoVerifiedBackup")
	} else {
		g.Copy = b.Artifact.URI
		age := func(t *m.Time) string {
			if t.IsZero() {
				return ""
			}
			return now.Sub(t.Time).Truncate(time.Second).String()
		}
		g.SnapshotAge = age(b.CreatedAt)
		g.ObjectAge = age(selected.Status.LastModified)
		g.VerificationAge = age(selected.Status.CompletedAt)
		g.VersionID = b.Artifact.VersionID
		g.RestoreDuration = selected.Status.RestoreDuration
		if selected.Status.CompletedAt.After(now) || !b.CreatedAt.IsZero() && b.CreatedAt.After(now) ||
			p.Spec.Source.ExistingBackups != nil && (selected.Status.LastModified.IsZero() || selected.Status.LastModified.After(now)) {
			g.reject("InvalidEvidenceTime")
		}
		if b.VerifiedAt.IsZero() || !b.VerifiedAt.Equal(selected.Status.CompletedAt) {
			g.reject("StatusOutdated")
		}
		for _, reason := range readiness.Objectives(now, cfg.Objectives, b, selected) {
			g.reject(reason)
		}
		if x := p.Spec.Source.ExistingBackups; x != nil && x.MaxAge != "" {
			limit, err := time.ParseDuration(string(x.MaxAge))
			if err != nil || selected.Status.LastModified.IsZero() || selected.Status.LastModified.After(now) || now.Sub(selected.Status.LastModified.Time) > limit {
				g.reject("BackupTooOld")
			}
		}
	}
	ready := meta.FindStatusCondition(p.Status.Conditions, "Ready")
	if ready == nil || ready.ObservedGeneration != p.Generation {
		g.reject("ReadinessUnknown")
	} else if ready.Status != "True" {
		g.reject(ready.Reason)
	}
	return g
}

func (o options) review(ctx context.Context, c client.Client, out io.Writer) int {
	list, err := verificationList(ctx, c, o.namespace)
	if err != nil {
		return apiError(ctx, err)
	}
	var results []verdict
	code := 0
	for _, name := range strings.Split(o.policy, ",") {
		var p api.BackupPolicy
		key := client.ObjectKey{Namespace: o.namespace, Name: name}
		err := c.Get(ctx, key, &p)
		if err != nil {
			if apierrors.IsNotFound(err) && o.command == "gate" {
				results = append(results, verdict{Policy: name, Status: "FAIL", Reasons: []string{"PolicyNotFound"}})
				code = 1
				continue
			}
			return apiError(ctx, err)
		}
		storage, err := policyStorage(ctx, c, &p)
		if err != nil {
			return apiError(ctx, err)
		}
		vs := records(&p, list)
		if o.command == "history" {
			return o.history(out, &p, vs, storage)
		}
		g := evaluate(&p, vs, time.Now(), storage)
		// Revalidate live backup availability, including pending retention.
		if g.Copy != "" && p.Spec.Source.ExistingBackups == nil {
			r := &api.Restore{ObjectMeta: m.ObjectMeta{Namespace: o.namespace}, Spec: api.RestoreSpec{PolicyRef: api.Name(name), Selection: "LatestVerified"}}
			b, err := controller.PreviewRestore(ctx, c, r)
			if requestTimedOut(ctx, err) || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
				return apiError(ctx, err)
			}
			if err != nil || b == nil || b.UID != p.Status.LastVerifiedBackup.UID || !b.Artifact.MatchesManagedCopy(p.Status.LastVerifiedBackup.Artifact) {
				g.reject("BackupUnavailable")
				g.Copy = ""
			}
		}
		if g.Status != "PASS" {
			code = 1
		}
		results = append(results, g)
	}
	if o.output == "json" {
		if json.NewEncoder(out).Encode(struct {
			Version int       `json:"version"`
			Results []verdict `json:"results"`
		}{1, results}) != nil {
			return 1
		}
	} else {
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "POLICY\tSTATUS\tATTEMPT\tVERIFIED COPY\tSNAPSHOT AGE\tOBJECT AGE\tVERIFIED AGO\tRESTORE\tREASONS\tWARNINGS")
		for _, g := range results {
			fmt.Fprintf(w, "%s\t%s\t%s\t%q\t%s\t%s\t%s\t%s\t%s\t%s\n", g.Policy, g.Status, g.Attempt, g.Copy, g.SnapshotAge, g.ObjectAge, g.VerificationAge, g.RestoreDuration, strings.Join(g.Reasons, ","), strings.Join(g.Warnings, ","))
		}
		if w.Flush() != nil {
			return 1
		}
	}
	return code
}
