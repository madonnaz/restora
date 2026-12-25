// Package clustercli submits and observes Restora operations using the caller's
// kubeconfig and RBAC. It never falls back to running an operation locally.
package clustercli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	api "github.com/madonnaz/restora/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type options struct {
	verification, input                                                    string
	command, policy, backup, kube, context, namespace, output, target, key string
	plan, wait, verified, yes, latest                                      bool
	timeout                                                                time.Duration
}

func parse(args []string) (options, error) {
	var o options
	if len(args) == 0 {
		return o, fmt.Errorf("command required")
	}
	o.command = args[0]
	f := flag.NewFlagSet(o.command, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&o.policy, "policy", "", "BackupPolicy name")
	if o.command == "verify" {
		f.StringVar(&o.backup, "backup", "", "Backup name")
	}
	f.StringVar(&o.kube, "kubeconfig", "", "kubeconfig file")
	f.StringVar(&o.context, "context", "", "kubeconfig context")
	f.StringVar(&o.namespace, "namespace", "", "namespace")
	f.StringVar(&o.namespace, "n", "", "namespace")
	if o.command == "report" {
		f.StringVar(&o.output, "format", "html", "html or json")
		f.StringVar(&o.verification, "verification", "", "Verification name")
		f.StringVar(&o.input, "input", "", "standalone or Kubernetes verification JSON")
		f.BoolVar(&o.latest, "latest", false, "latest attempt")
	} else {
		f.StringVar(&o.output, "output", "table", "table or json")
	}
	f.DurationVar(&o.timeout, "timeout", 2*time.Hour, "client timeout")
	switch o.command {
	case "backup":
		f.BoolVar(&o.verified, "wait-verified", false, "wait for this backup to be verified")
	case "restore":
		f.BoolVar(&o.plan, "plan", false, "preview latest verified backup")
		f.BoolVar(&o.yes, "yes", false, "confirm restore")
		f.BoolVar(&o.latest, "latest-verified", false, "restore newest verified backup")
		f.StringVar(&o.target, "target-url-secret", "", "target Secret")
		f.StringVar(&o.key, "target-url-key", "DATABASE_URL", "target Secret key")
	case "verify", "list", "report", "doctor":
	default:
		return o, fmt.Errorf("unknown command")
	}
	if o.command == "report" {
		if f.Parse(args[1:]) != nil || f.NArg() != 0 || o.timeout <= 0 || o.output != "html" && o.output != "json" {
			return o, fmt.Errorf("%s", reportUsage)
		}
		sources := 0
		for _, selected := range []bool{o.latest, o.input != "", o.verification != ""} {
			if selected {
				sources++
			}
		}
		if sources != 1 || (o.policy != "" && !o.latest) || (o.input != "" && (o.namespace != "" || o.context != "" || o.kube != "")) {
			return o, fmt.Errorf("%s", reportUsage)
		}
		return o, nil
	}
	if o.command != "list" && o.command != "doctor" {
		f.BoolVar(&o.wait, "wait", false, "wait until completion")
	}
	if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || o.timeout <= 0 || o.wait && o.verified || o.output != "table" && o.output != "json" {
		return o, fmt.Errorf("invalid flags")
	}
	if (o.policy == "") == (o.backup == "") {
		return o, fmt.Errorf("specify one of --policy or --backup")
	}
	if o.plan && (o.yes || o.wait) {
		return o, fmt.Errorf("plan cannot execute a restore")
	}
	if o.command == "restore" && !o.plan && (!o.latest || o.target == "" || o.key == "") {
		return o, fmt.Errorf("restore requires --latest-verified and --target-url-secret")
	}
	return o, nil
}

func Execute(ctx context.Context, args []string) int {
	if len(args) == 2 && args[0] == "report" && (args[1] == "--help" || args[1] == "-h") {
		fmt.Println(reportUsage)
		return 0
	}
	o, err := parse(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if o.input != "" {
		return offlineReport(o.input, o.output)
	}
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = o.kube
	config := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, &clientcmd.ConfigOverrides{CurrentContext: o.context, Context: clientcmdapi.Context{Namespace: o.namespace}})
	rest, err := config.ClientConfig()
	if err != nil {
		return fail(2, "cannot load kubeconfig")
	}
	o.namespace, _, err = config.Namespace()
	if err != nil {
		return fail(2, "cannot resolve namespace")
	}
	scheme := runtime.NewScheme()
	if api.AddToScheme(scheme) != nil {
		return fail(1, "scheme registration failed")
	}
	c, err := client.New(rest, client.Options{Scheme: scheme})
	if err != nil {
		return fail(1, "cannot initialize Kubernetes client")
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	return o.run(ctx, c, os.Stdin, os.Stdout)
}

func fail(code int, msg string) int { fmt.Fprintln(os.Stderr, msg); return code }
func requestTimedOut(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || apierrors.IsTimeout(err) || apierrors.IsServerTimeout(err)
}
func apiError(ctx context.Context, err error) int {
	switch {
	case requestTimedOut(ctx, err):
		return fail(4, "Kubernetes operation timed out")
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		return fail(1, "Kubernetes access denied")
	case apierrors.IsNotFound(err):
		return fail(1, "Kubernetes resource not found")
	case apierrors.IsInvalid(err):
		return fail(2, "invalid Kubernetes resource")
	default:
		return fail(1, "Kubernetes request failed")
	}
}

type row struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	UID      string `json:"uid"`
	Phase    string `json:"phase"`
	Scope    string `json:"scope,omitempty"`
	Verified string `json:"verification,omitempty"`
}

func describe(obj client.Object) row {
	r := row{Name: obj.GetName(), UID: string(obj.GetUID())}
	switch x := obj.(type) {
	case *api.Backup:
		r.Kind = "Backup"
		r.Phase = x.Status.Phase
		if x.Status.Artifact != nil {
			r.Scope = x.Status.Artifact.Scope
		}
		if x.Status.Verification != nil {
			r.Verified = x.Status.Verification.Phase
		}
		if x.Status.Stage == "Pruned" || x.Status.Stage == "Pruning" || x.Status.Stage == "PruneFailed" {
			r.Phase = x.Status.Stage
			r.Verified = ""
		}
	case *api.Verification:
		r.Kind = "Verification"
		r.Scope = x.Status.Scope
		r.Phase = x.Status.Phase
	case *api.Restore:
		r.Kind = "Restore"
		if b := x.Status.ResolvedBackup; b != nil {
			r.Scope = b.Scope
			if r.Scope == "" && b.Artifact != nil {
				r.Scope = b.Artifact.Scope
			}
		}
		r.Phase = x.Status.Phase
	}
	if r.Phase == "" {
		r.Phase = "Pending"
	}
	return r
}

func (o options) print(w io.Writer, rows []row) error {
	for _, r := range rows {
		if r.Scope == "partial" || r.Scope == "unknown" {
			fmt.Fprintf(os.Stderr, "Warning: %s has %s backup scope\n", r.Name, r.Scope)
		}
	}
	if o.output == "json" {
		if o.command != "list" && o.command != "doctor" {
			return json.NewEncoder(w).Encode(rows[0])
		}
		return json.NewEncoder(w).Encode(rows)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tNAME\tUID\tPHASE\tSCOPE\tVERIFICATION")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Kind, r.Name, r.UID, r.Phase, r.Scope, r.Verified)
	}
	return tw.Flush()
}

func (o options) list(ctx context.Context, c client.Client, out io.Writer) int {
	var list api.BackupList
	if err := c.List(ctx, &list, client.InNamespace(o.namespace)); err != nil {
		return apiError(ctx, err)
	}
	sort.Slice(list.Items, func(i, j int) bool {
		return list.Items[i].CreationTimestamp.Time.After(list.Items[j].CreationTimestamp.Time)
	})
	rows := []row{}
	for i := range list.Items {
		b := &list.Items[i]
		if string(b.Spec.PolicyRef) == o.policy {
			rows = append(rows, describe(b))
		}
	}
	if o.print(out, rows) != nil {
		return 1
	}
	return 0
}

func (o options) run(ctx context.Context, c client.Client, in io.Reader, out io.Writer) int {
	if o.command == "report" {
		return o.report(ctx, c, out)
	}
	if o.command == "doctor" || o.plan {
		return o.preview(ctx, c, out)
	}
	if o.command == "list" {
		return o.list(ctx, c, out)
	}
	policy := api.Name(o.policy)
	metadata := metav1.ObjectMeta{GenerateName: "restora-" + o.command + "-", Namespace: o.namespace}
	var obj client.Object
	switch o.command {
	case "backup":
		if o.verified {
			var p api.BackupPolicy
			if err := c.Get(ctx, client.ObjectKey{Namespace: o.namespace, Name: o.policy}, &p); err != nil {
				return apiError(ctx, err)
			}
			if p.Spec.Verification == nil || !p.Spec.Verification.Enabled {
				return fail(2, "verification disabled")
			}
			metadata.Annotations = map[string]string{"restora.sh/verify-now": "true"}
		}
		obj = &api.Backup{ObjectMeta: metadata, Spec: api.BackupSpec{PolicyRef: policy}}
	case "verify":
		obj = &api.Verification{ObjectMeta: metadata, Spec: api.VerificationSpec{PolicyRef: policy, BackupRef: api.Name(o.backup)}}
	case "restore":
		if !o.yes {
			fmt.Fprintf(os.Stderr, "Restore the latest verified copy of %s/%s to Secret %s (%s)? Type yes: ", o.namespace, o.policy, o.target, o.key)
			line, err := bufio.NewReader(in).ReadString('\n')
			if err != nil || strings.TrimSpace(line) != "yes" {
				return fail(2, "restore cancelled")
			}
		}
		obj = &api.Restore{ObjectMeta: metadata, Spec: api.RestoreSpec{
			PolicyRef: policy, Selection: "LatestVerified",
			Target: api.Target{Postgres: api.Connection{Auth: api.Auth{URLSecretRef: &api.KeyRef{Name: api.Name(o.target), Key: api.Name(o.key)}}}},
		}}
	default:
		return 2
	}
	if err := c.Create(ctx, obj); err != nil {
		return apiError(ctx, err)
	}
	code := 0
	if o.wait || o.verified {
		code = waitFor(ctx, c, obj, o.verified, time.Second)
	}
	if o.print(out, []row{describe(obj)}) != nil && code == 0 {
		return 1
	}
	return code
}
