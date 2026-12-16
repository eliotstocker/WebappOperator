// Package main is the entrypoint for the unified webapp-operator binary.
package main

import (
	"flag"
	"fmt"
	"os"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/cache"
	"github.com/eliotstocker/webapp-operator/internal/oci"
	"github.com/eliotstocker/webapp-operator/internal/version"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(webappv1alpha1.AddToScheme(scheme))
	utilruntime.Must(networkingv1.AddToScheme(scheme))
	utilruntime.Must(discoveryv1.AddToScheme(scheme))
	utilruntime.Must(corev1.AddToScheme(scheme))
	utilruntime.Must(coordinationv1.AddToScheme(scheme))
}

func main() {
	var httpAddr string
	var cacheDir string
	var serviceName string
	var servicePort int
	var operatorNamespace string
	var enableLeaderElection bool
	var printVersion bool

	flag.StringVar(&httpAddr, "http-bind-address", ":8080", "The address the unified HTTP server binds to.")
	flag.StringVar(&cacheDir, "cache-dir", "/tmp/webapp-cache", "The directory where OCI layers are unpacked.")
	flag.StringVar(&serviceName, "service-name", "webapp-operator", "The Kubernetes service name for ingress backends.")
	flag.IntVar(&servicePort, "service-port", 80, "The Kubernetes service port for ingress backends.")
	flag.StringVar(&operatorNamespace, "operator-namespace", "default", "Namespace where operator pods are running.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", true, "Enable leader election for controller manager.")
	flag.BoolVar(&printVersion, "version", false, "Print version and exit.")

	opts := zap.Options{Development: true}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	if printVersion {
		fmt.Printf("webapp-operator version %s\n", version.Version)
		os.Exit(0)
	}

	printBanner(os.Stderr, version.Version)

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
		operatorNamespace = ns
	}
	podName := os.Getenv("POD_NAME")
	if podName == "" {
		podName = "local-dev"
	}

	cacheMgr, err := cache.NewDiskManager(cacheDir)
	if err != nil {
		setupLog.Error(err, "unable to initialize cache manager")
		os.Exit(1)
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                        scheme,
		Metrics:                       metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress:        "0",
		LeaderElection:                enableLeaderElection,
		LeaderElectionID:              leaderElectionID,
		LeaderElectionNamespace:       operatorNamespace,
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	if err := setupOperator(mgr, operatorOptions{
		HTTPAddr:             httpAddr,
		CacheManager:         cacheMgr,
		Puller:               oci.NewPuller(),
		ServiceName:          serviceName,
		ServicePort:          int32(servicePort),
		OperatorNamespace:    operatorNamespace,
		PodName:              podName,
		EnableLeaderElection: enableLeaderElection,
	}); err != nil {
		setupLog.Error(err, "unable to configure operator")
		os.Exit(1)
	}

	setupLog.Info("Starting webapp-operator unified manager", "version", version.Version)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}
