package clustercli

import (
	"context"
	"fmt"
	"io"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/pkg/report"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// waitFor follows the submitted resource UID, never aggregate policy health.
func waitFor(ctx context.Context, c client.Client, obj client.Object, verified bool, interval time.Duration) int {
	return waitProgress(ctx, c, obj, verified, interval, nil)
}
func waitProgress(ctx context.Context, c client.Client, obj client.Object, verified bool, interval time.Duration, out io.Writer) int {
	last := ""
	show := func(x client.Object) {
		if out == nil {
			return
		}
		var stage string
		switch v := x.(type) {
		case *api.Backup:
			stage = v.Status.Stage
		case *api.Verification:
			stage = v.Status.Stage
		case *api.Restore:
			stage = v.Status.Stage
		}
		text := fmt.Sprintf("%s %s %s", x.GetName(), safeCell(describe(x).Phase), safeCell(stage))
		if text != last {
			fmt.Fprintln(out, text)
			last = text
		}
	}
	key, uid := client.ObjectKeyFromObject(obj), obj.GetUID()
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		if err := c.Get(ctx, key, obj); err != nil {
			return apiError(ctx, err)
		}
		if uid == "" || obj.GetUID() != uid {
			return fail(1, "operation replaced")
		}
		if !verified || describe(obj).Phase != "Succeeded" {
			show(obj)
		}
		switch describe(obj).Phase {
		case "Succeeded":
			if !verified {
				return 0
			}
			b, ok := obj.(*api.Backup)
			if !ok {
				return 2
			}
			if link := b.Status.Verification; link != nil && link.Ref != "" {
				var check api.Verification
				if err := c.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: link.Ref}, &check); err != nil {
					return apiError(ctx, err)
				}
				if check.Labels["restora.sh/backup-uid"] != string(uid) || string(check.Spec.BackupRef) != key.Name {
					return fail(1, "verification does not belong to this backup")
				}
				show(&check)
				switch check.Status.Phase {
				case "Succeeded":
					if check.Status.BackupUID != string(uid) || !b.Status.Artifact.MatchesManagedCopy(check.Status.Artifact) {
						return fail(1, "verification does not match the published artifact")
					}
					return 0
				case "Failed":
					return failureCode(&check)
				}
			}
		case "Pruning", "Pruned", "PruneFailed":
			return fail(6, "backup no longer available")
		case "Failed":
			return failureCode(obj)
		case "OutcomeUnknown":
			return fail(5, "restore outcome unknown; inspect the target before retrying")
		}
		select {
		case <-ctx.Done():
			return fail(4, "waiting stopped; the operation may still be running")
		case <-tick.C:
		}
	}
}

func failureCode(obj client.Object) int {
	var status api.OperationStatus
	switch x := obj.(type) {
	case *api.Backup:
		status = x.Status.OperationStatus
	case *api.Verification:
		status = x.Status.OperationStatus
		if x.Status.Summary != nil && x.Status.Summary.Failed > 0 {
			return fail(3, "data checks failed")
		}
	case *api.Restore:
		status = x.Status.OperationStatus
	}
	for _, condition := range status.Conditions {
		if condition.Type != "Succeeded" {
			continue
		}
		if advice := report.Advice(condition.Reason); advice != "" && condition.Reason != "DeadlineExceeded" && condition.Reason != "OutcomeUnknown" {
			return fail(1, condition.Reason+" — "+advice)
		}
		switch condition.Reason {
		case "OutcomeUnknown":
			return fail(5, "restore outcome unknown")
		case "DeadlineExceeded":
			return fail(4, "operation timed out")
		case "NoMatchingArtifact", "NoVerifiedBackup", "NoSuccessfulBackup":
			return fail(6, "no matching backup")
		case "InvalidConfiguration":
			return fail(2, "invalid configuration")
		case "ChecksFailed", "CheckFailed":
			return fail(3, "data checks failed")
		}
	}
	return fail(1, "operation failed")
}
