package clustercli

import (
	"context"
	"io"
	"os"

	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/htmlreport"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const reportUsage = "restora report (--latest [--policy NAME] | --verification NAME | --input FILE_OR_DASH) [--format html|json] [-n NAMESPACE]"

func (o options) report(ctx context.Context, c client.Reader, out io.Writer) int {
	var v api.Verification
	var previous *api.Snapshot
	key := client.ObjectKey{Namespace: o.namespace, Name: o.verification}
	switch {
	case o.policy != "":
		var p api.BackupPolicy
		if err := c.Get(ctx, client.ObjectKey{Namespace: o.namespace, Name: o.policy}, &p); err != nil {
			return apiError(ctx, err)
		}
		attempt := p.Status.LastVerificationAttempt
		if attempt == nil || attempt.Name == "" || attempt.UID == "" {
			return fail(1, "no recorded verification attempt")
		}
		key.Name = attempt.Name
		if err := c.Get(ctx, key, &v); err != nil {
			return apiError(ctx, err)
		}
		if string(v.UID) != attempt.UID || (v.Status.PolicyUID != "" && v.Status.PolicyUID != string(p.UID)) {
			return fail(1, "verification identity changed")
		}
		previous = p.Status.LastVerifiedBackup
	case o.latest:
		var list api.VerificationList
		if err := c.List(ctx, &list, client.InNamespace(o.namespace)); err != nil {
			return apiError(ctx, err)
		}
		if len(list.Items) == 0 {
			return fail(1, "no verifications in namespace")
		}
		v = list.Items[0]
		tied := false
		for _, item := range list.Items[1:] {
			if item.CreationTimestamp.After(v.CreationTimestamp.Time) {
				v = item
				tied = false
			} else if item.CreationTimestamp.Equal(&v.CreationTimestamp) {
				tied = true
			}
		}
		if tied {
			return fail(1, "multiple latest verifications, specify --verification NAME")
		}
	default:
		if err := c.Get(ctx, key, &v); err != nil {
			return apiError(ctx, err)
		}
	}
	if err := htmlreport.ExportVerification(out, &v, previous, o.output); err != nil {
		return fail(1, "cannot render verification report")
	}
	return 0
}

func offlineReport(path, format string) int {
	f := os.Stdin
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return fail(1, "cannot open verification JSON")
		}
		defer file.Close()
		f = file
	}
	if err := htmlreport.ExportFromJSON(os.Stdout, f, format); err != nil {
		return fail(1, err.Error())
	}
	return 0
}
