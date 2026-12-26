package jobs

import (
	"encoding/json"
	"fmt"
	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/run"
	batch "k8s.io/api/batch/v1"
	v "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	m "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"strings"
	"time"
)

type Settings struct {
	Runners struct {
		Profiles map[string]map[string]string
		Postgres map[string]string
		Percona  string
	}
	History    struct{ SuccessfulLimit, FailedLimit int }
	Storage    struct{ HealthCheckInterval string }
	Defaults   map[string]api.VerificationOptions
	Scheduling map[string]struct {
		NodeSelector      map[string]string
		Tolerations       []v.Toleration
		Affinity          *v.Affinity
		PriorityClassName string
	}
	Concurrency map[string]int
	Cleanup     struct{ SuccessfulJobTTL, FailedJobTTL string }
	Security    struct{ AllowedSecrets, AllowedEndpoints, AllowedRoleARNs []string }
}

func allowed(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return len(list) == 0
}
func (cfg Settings) Build(name, ns, image, sa string, t run.Task, opts api.VerificationOptions, remaining time.Duration) (*batch.Job, error) {
	group := map[string]string{"discover": "discovery", "verify": "verification"}[t.Operation]
	if group == "" {
		group = t.Operation
	}
	sch := cfg.Scheduling[group]
	labels := map[string]string{"restora.sh/operation-uid": t.UID, "restora.sh/job": group}
	if t.PolicyUID != "" {
		labels["restora.sh/policy-uid"] = t.PolicyUID
	}
	// Match the unprivileged user and writable directory ownership in each image.
	work := "/work"
	id := int64(999)
	if t.Major == "percona" {
		id = 1001
		work = "/var/lib/mysql"
	}
	p := v.PodSpec{ServiceAccountName: sa, RestartPolicy: v.RestartPolicyNever, AutomountServiceAccountToken: ptr.To(false), NodeSelector: sch.NodeSelector, Tolerations: sch.Tolerations, Affinity: sch.Affinity, PriorityClassName: sch.PriorityClassName,
		SecurityContext: &v.PodSecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(id), RunAsGroup: ptr.To(id), FSGroup: ptr.To(id), SeccompProfile: &v.SeccompProfile{Type: v.SeccompProfileTypeRuntimeDefault}}}
	size := resource.MustParse("10Gi")
	vol := v.Volume{Name: "work"}
	if s := opts.Scratch; s != nil && s.EphemeralVolume != nil {
		x := s.EphemeralVolume
		spec := v.PersistentVolumeClaimSpec{AccessModes: []v.PersistentVolumeAccessMode{v.ReadWriteOnce}, Resources: v.VolumeResourceRequirements{Requests: v.ResourceList{v.ResourceStorage: x.Size}}}
		if x.StorageClassName != "" {
			spec.StorageClassName = &x.StorageClassName
		}
		vol.Ephemeral = &v.EphemeralVolumeSource{VolumeClaimTemplate: &v.PersistentVolumeClaimTemplate{Spec: spec}}
	} else {
		if s != nil && s.EmptyDir != nil {
			size = s.EmptyDir.SizeLimit
		}
		vol.EmptyDir = &v.EmptyDirVolumeSource{SizeLimit: &size}
	}
	p.Volumes = []v.Volume{vol}
	task, err := json.Marshal(t)
	if err != nil || len(task) > 120000 {
		return nil, fmt.Errorf("TaskTooLarge")
	}
	// Kubernetes expands $(VAR) in literal environment values. Escape the task to preserve SQL.
	raw := strings.ReplaceAll(string(task), "$", "$$")
	c := v.Container{Name: "runner", Image: image, ImagePullPolicy: v.PullIfNotPresent, Args: []string{t.Operation}, Env: []v.EnvVar{{Name: "RESTORA_TASK", Value: raw}, {Name: "RESTORA_TERMINATION", Value: "1"}},
		VolumeMounts:    []v.VolumeMount{{Name: "work", MountPath: work}},
		SecurityContext: &v.SecurityContext{AllowPrivilegeEscalation: ptr.To(false), ReadOnlyRootFilesystem: ptr.To(true), Capabilities: &v.Capabilities{Drop: []v.Capability{"ALL"}}}}
	if opts.Resources != nil {
		c.Resources = *opts.Resources
	}
	offline := c.DeepCopy()
	offline.Args = []string{"sandbox"}
	permitted := true
	check := func(s api.Name) {
		if !allowed(cfg.Security.AllowedSecrets, string(s)) {
			permitted = false
		}
	}
	secret := func(env string, n, key api.Name, def string, optional bool) {
		check(n)
		if key == "" {
			key = api.Name(def)
		}
		c.Env = append(c.Env, v.EnvVar{Name: env, ValueFrom: &v.EnvVarSource{SecretKeyRef: &v.SecretKeySelector{LocalObjectReference: v.LocalObjectReference{Name: string(n)}, Key: string(key), Optional: &optional}}})
	}
	mount := func(n, key api.Name, def, path string) {
		check(n)
		if key == "" {
			key = api.Name(def)
		}
		name := fmt.Sprintf("secret-%d", len(p.Volumes))
		p.Volumes = append(p.Volumes, v.Volume{Name: name, VolumeSource: v.VolumeSource{Secret: &v.SecretVolumeSource{SecretName: string(n), Items: []v.KeyToPath{{Key: string(key), Path: "value"}}}}})
		c.VolumeMounts = append(c.VolumeMounts, v.VolumeMount{Name: name, MountPath: path, SubPath: "value", ReadOnly: true})
	}
	if t.Operation != "discover" {
		if t.S3.Endpoint != "" && !allowed(cfg.Security.AllowedEndpoints, t.S3.Endpoint) {
			permitted = false
		}
		if a := t.S3.Auth; a != nil {
			if a.AssumeRole != nil && !allowed(cfg.Security.AllowedRoleARNs, string(a.AssumeRole.RoleARN)) {
				permitted = false
			}
			if a.SecretRef != nil {
				for _, k := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
					secret(k, a.SecretRef.Name, "", k, k == "AWS_SESSION_TOKEN")
				}
			}
			if a.SSL != nil && a.SSL.CASecretRef != nil {
				k := a.SSL.CASecretRef
				mount(k.Name, k.Key, "ca.crt", "/s3/ca.crt")
			}
		}
	}
	if db := t.Postgres; db != nil {
		a := db.Auth
		if x := a.URLSecretRef; x != nil {
			secret("DATABASE_URL", x.Name, x.Key, "DATABASE_URL", false)
		}
		if x := a.SecretRef; x != nil {
			secret("DB_USER", x.Name, x.UsernameKey, "username", false)
			secret("DB_PASSWORD", x.Name, x.PasswordKey, "password", false)
		}
		if a.SSL != nil {
			if x := a.SSL.CASecretRef; x != nil {
				mount(x.Name, x.Key, "ca.crt", "/tls/ca.crt")
			}
			if x := a.SSL.ClientCertSecretRef; x != nil {
				mount(x.Name, x.CertKey, "tls.crt", "/tls/tls.crt")
				mount(x.Name, x.KeyKey, "tls.key", "/tls/tls.key")
			}
		}
	}
	if !permitted {
		return nil, fmt.Errorf("AccessDenied")
	}
	if t.Operation == "verify" {
		c.Name = "fetch"
		c.Args = []string{"fetch"}
		p.InitContainers = []v.Container{c}
		c = *offline
	}
	p.Containers = []v.Container{c}
	return &batch.Job{ObjectMeta: m.ObjectMeta{Name: name, Namespace: ns, Labels: labels}, Spec: batch.JobSpec{BackoffLimit: ptr.To(int32(0)), ActiveDeadlineSeconds: ptr.To(max(int64(remaining.Seconds()), 1)), Template: v.PodTemplateSpec{ObjectMeta: m.ObjectMeta{Labels: labels}, Spec: p}}}, nil
}
