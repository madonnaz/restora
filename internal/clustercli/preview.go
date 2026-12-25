package clustercli

import (
	"context"
	"encoding/json"
	"io"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/controller"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (o options) preview(ctx context.Context, c client.Client, out io.Writer) int {
	data := map[string]any{"policy": o.policy, "namespace": o.namespace, "readOnly": true}
	code := 0
	if o.plan {
		r := &api.Restore{ObjectMeta: metav1.ObjectMeta{Namespace: o.namespace}, Spec: api.RestoreSpec{PolicyRef: api.Name(o.policy), Selection: "LatestVerified"}}
		if o.target != "" {
			r.Spec.Target.Postgres.Auth.URLSecretRef = &api.KeyRef{Name: api.Name(o.target), Key: api.Name(o.key)}
		}
		b, err := controller.PreviewRestore(ctx, c, r)
		if err != nil {
			switch err.Error() {
			case "NoVerifiedBackup", "SourceEqualsTarget", "InvalidSource", "PolicyNotFound", "StorageChanged", "StorageNotFound", "NoMatchingArtifact":
				return fail(1, err.Error())
			}
			return apiError(ctx, err)
		}
		data["backup"] = b
		if b.CreatedAt != nil {
			data["age"] = time.Since(b.CreatedAt.Time).Truncate(time.Second).String()
		}
		data["notice"] = "Cluster metadata only. Inspect the manifest for exclusions. Execution reselects the backup and checks the archive and empty target."
	} else {
		var p api.BackupPolicy
		if err := c.Get(ctx, client.ObjectKey{Namespace: o.namespace, Name: o.policy}, &p); err != nil {
			return apiError(ctx, err)
		}
		health := func(name string, gen int64, s api.CommonStatus) {
			ready := "Unknown"
			for _, cond := range s.Conditions {
				if cond.Type == "Ready" {
					ready = string(cond.Status)
					data[name+"Reason"] = cond.Reason
				}
			}
			if s.ObservedGeneration != gen {
				ready = "Outdated"
			}
			data[name+"Ready"] = ready
			if ready != "True" {
				code = 1
			}
		}
		health("policy", p.Generation, p.Status.CommonStatus)
		data["suspended"] = p.Spec.Suspend
		data["lastAttempt"] = p.Status.LastVerificationAttempt
		data["lastVerified"] = p.Status.LastVerifiedBackup
		data["notice"] = "Recorded Kubernetes status only. No Secret, S3, database or runner access."
		storage, err := policyStorage(ctx, c, &p)
		if err != nil {
			return apiError(ctx, err)
		}
		if ref := p.Spec.Storage.Ref; ref != "" {
			data["storage"] = ref
			if storage == nil {
				data["storageReady"] = "Missing"
				code = 1
			} else {
				data["accessMode"] = storage.Spec.AccessMode
				health("storage", storage.Generation, storage.Status.CommonStatus)
			}
		}
		if v := p.Spec.Verification; v != nil {
			data["verificationEnabled"] = v.Enabled
			data["scratch"] = v.Scratch
			data["checkCount"] = len(v.Checks)

		}
		if x := p.Spec.Source.ExistingBackups; x != nil {
			data["selector"] = x
		}
	}
	enc := json.NewEncoder(out)
	if o.output != "json" {
		enc.SetIndent("", "  ")
	}
	if enc.Encode(data) != nil {
		return fail(1, "cannot write preview")
	}
	return code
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
