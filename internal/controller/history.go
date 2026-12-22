package controller

import (
	"context"
	"sort"
	"strings"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type historyItem struct {
	object    client.Object
	finished  time.Time
	protected bool
}

// History is independent of S3 retention. Never drop the evidence needed to
// identify a live artifact, the latest verification, or an uncertain restore.
func (c *Controller) history(ctx context.Context, p *api.BackupPolicy, bs []api.Backup, vs []api.Verification) error {
	limits := c.Config.History
	if limits.SuccessfulLimit <= 0 && limits.FailedLimit <= 0 {
		return nil
	}
	var rs api.RestoreList
	if err := c.List(ctx, &rs, client.InNamespace(p.Namespace)); err != nil {
		return err
	}
	groups := map[string][]historyItem{}
	add := func(kind string, o client.Object, s api.OperationStatus, protect bool) {
		if s.PolicyUID != string(p.UID) || s.CompletedAt == nil || (s.Phase != "Succeeded" && s.Phase != "Failed") || o.GetDeletionTimestamp() != nil {
			return
		}
		key := kind + s.Phase

		groups[key] = append(groups[key], historyItem{o, s.CompletedAt.Time, protect || o.GetAnnotations()["restora.sh/pinned"] == "true" || o.GetAnnotations()["restora.sh/pinned-until"] != ""})
	}
	refs := map[string]bool{}
	for i := range bs {
		b := &bs[i]
		if b.Status.Verification != nil && b.Status.Stage != "Pruned" {
			refs[b.Status.Verification.Ref] = true
		}
		add("backup", b, b.Status.OperationStatus, b.Status.Stage != "Pruned" && (b.Status.Phase == "Succeeded" || b.Status.Artifact != nil))
	}
	// A failed recheck invalidates earlier successes for the same external
	// object. The success and failure history limits are independent, so
	// keep that failure until the older successful evidence is gone.
	type artifactKey struct{ uri, version string }
	latest := map[artifactKey]*api.Verification{}
	passed := map[artifactKey]bool{}
	for i := range vs {
		v := &vs[i]
		s := v.Status
		if s.PolicyUID != string(p.UID) || s.BackupUID != "" || !done(s.Phase) || s.Artifact == nil {
			continue
		}
		key := artifactKey{s.Artifact.URI, s.Artifact.VersionID}
		if s.Phase == "Succeeded" {
			passed[key] = true
		}
		if prev := latest[key]; prev == nil || newerResult(s.OperationStatus, prev.Status.OperationStatus, v.ObjectMeta, prev.ObjectMeta) {
			latest[key] = v
		}
	}
	for key := range passed {
		if v := latest[key]; v.Status.Phase != "Succeeded" {
			refs[v.Name] = true
		}
	}
	for i := range vs {
		v := &vs[i]
		add("verify", v, v.Status.OperationStatus, refs[v.Name])
	}
	for i := range rs.Items {
		r := &rs.Items[i]
		add("restore", r, r.Status.OperationStatus, false)
	}
	for key, items := range groups {
		limit := limits.SuccessfulLimit
		if strings.HasSuffix(key, "Failed") {
			limit = limits.FailedLimit
		}
		if limit <= 0 || len(items) <= limit {
			continue
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].finished.Equal(items[j].finished) {
				return items[i].object.GetUID() > items[j].object.GetUID()
			}
			return items[i].finished.After(items[j].finished)
		})
		for _, item := range items[limit:] {
			if item.protected {
				continue
			}
			o := item.object
			uid, rv := o.GetUID(), o.GetResourceVersion()
			if uid == "" || rv == "" {
				continue
			}
			if err := client.IgnoreNotFound(c.Delete(ctx, o, client.Preconditions{UID: &uid, ResourceVersion: &rv})); err != nil {
				return err
			}
		}
	}
	return nil
}
