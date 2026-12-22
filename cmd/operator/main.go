package main

import (
	"encoding/json"
	api "github.com/madonnaz/restora/api/v1alpha1"
	"github.com/madonnaz/restora/internal/controller"
	"github.com/madonnaz/restora/internal/version"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"os"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"strings"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	ctrl.SetLogger(zap.New())
	must(api.AddToScheme(scheme.Scheme))
	ns := os.Getenv("RESTORA_NAMESPACE")
	if ns == "" {
		ns = "default"
	}
	watch := os.Getenv("RESTORA_NAMESPACES")
	if watch == "" {
		watch = ns
	}
	opt := ctrl.Options{Scheme: scheme.Scheme, LeaderElection: true, LeaderElectionID: "operator.restora.sh", LeaderElectionNamespace: ns, HealthProbeBindAddress: ":8081", Metrics: server.Options{BindAddress: ":8080"}}
	if watch != "*" {
		opt.Cache.DefaultNamespaces = map[string]cache.Config{}
		for _, n := range strings.Split(watch, ",") {
			if n == "" {
				panic("empty namespace")
			}
			opt.Cache.DefaultNamespaces[n] = cache.Config{}
		}
	}
	opt.Client.Cache = &client.CacheOptions{DisableFor: []client.Object{&corev1.ConfigMap{}, &api.Backup{}, &api.Verification{}, &api.BackupPolicy{}, &api.Restore{}}}
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), opt)
	must(err)
	c := controller.Controller{Client: mgr.GetClient(), Image: os.Getenv("RESTORA_RUNNER_IMAGE"), SA: os.Getenv("RESTORA_RUNNER_SA")}
	if c.Image == "" {
		c.Image = version.Runner("%s")
	}
	if s := os.Getenv("RESTORA_SETTINGS"); s != "" {
		must(json.Unmarshal([]byte(s), &c.Config))
	}
	must(c.Setup(mgr))
	must(mgr.AddHealthzCheck("healthz", healthz.Ping))
	must(mgr.AddReadyzCheck("readyz", healthz.Ping))
	must(mgr.Start(ctrl.SetupSignalHandler()))
}
