// Package main is the entrypoint for the unified webapp-operator binary.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/cache"
	"github.com/eliotstocker/webapp-operator/internal/controller"
	"github.com/eliotstocker/webapp-operator/internal/oci"
	"github.com/eliotstocker/webapp-operator/internal/server"
	"github.com/eliotstocker/webapp-operator/internal/syncer"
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

// nonLeaderFunc adapts a Runnable function so controller-runtime runs it immediately
// after cache sync without waiting to win leader election.
type nonLeaderFunc func(context.Context) error

func (f nonLeaderFunc) Start(ctx context.Context) error {
	return f(ctx)
}

func (nonLeaderFunc) NeedLeaderElection() bool {
	return false
}

type operatorOptions struct {
	HTTPAddr             string
	Listener             net.Listener
	CacheManager         cache.Manager
	Puller               oci.Puller
	ServiceName          string
	ServicePort          int32
	OperatorNamespace    string
	PodName              string
	EnableLeaderElection bool
	GetLeaderAddress     func(context.Context) (string, error)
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
		LeaderElectionID:              "webapp-operator-leader.webapp.io",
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

func setupOperator(mgr ctrl.Manager, opts operatorOptions) error {
	if opts.Puller == nil {
		opts.Puller = oci.NewPuller()
	}

	staticRouter := server.NewRouter(opts.CacheManager)
	syncTracker := syncer.NewTracker()
	syncEvents := make(chan event.GenericEvent, 128)
	var ready atomic.Bool

	syncTracker.SetOnSync(func(req syncer.SyncRequest) {
		evt := event.GenericEvent{
			Object: &webappv1alpha1.WebsiteRevision{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: req.Namespace,
					Name:      req.Revision,
				},
			},
		}
		select {
		case syncEvents <- evt:
		default:
		}
	})

	// Unified HTTP multiplexer: single port for traffic, health, and peer sync
	rootMux := http.NewServeMux()
	rootMux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	rootMux.HandleFunc("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			http.Error(w, "caches not synced", http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	rootMux.Handle("/internal/sync", syncTracker)
	rootMux.Handle("/", staticRouter)

	// Register via manager.Server with OnlyServeWhenLeader=false so controller-runtime starts it
	// in runnables.HTTPServers immediately without waiting for leader election.
	shutdownTimeout := 10 * time.Second
	if err := mgr.Add(&manager.Server{
		Name: "http",
		Server: &http.Server{
			Addr:    opts.HTTPAddr,
			Handler: rootMux,
		},
		Listener:            opts.Listener,
		OnlyServeWhenLeader: false,
		ShutdownTimeout:     &shutdownTimeout,
	}); err != nil {
		return fmt.Errorf("unable to add HTTP server to manager: %w", err)
	}

	isLeader := func() bool {
		if !opts.EnableLeaderElection {
			return true
		}
		select {
		case <-mgr.Elected():
			return true
		default:
			return false
		}
	}

	httpPort := "8080"
	if _, parsedPort, err := net.SplitHostPort(opts.HTTPAddr); err == nil && parsedPort != "" {
		httpPort = parsedPort
	}

	getLeaderAddr := opts.GetLeaderAddress
	if getLeaderAddr == nil {
		getLeaderAddr = func(ctx context.Context) (string, error) {
			var lease coordinationv1.Lease
			if err := mgr.GetClient().Get(ctx, client.ObjectKey{Namespace: opts.OperatorNamespace, Name: "webapp-operator-leader.webapp.io"}, &lease); err != nil {
				return "", err
			}
			if lease.Spec.HolderIdentity == nil {
				return "", fmt.Errorf("no leader elected")
			}
			leaderPod := strings.Split(*lease.Spec.HolderIdentity, "_")[0]

			var epList discoveryv1.EndpointSliceList
			listOpts := []client.ListOption{client.InNamespace(opts.OperatorNamespace)}
			if opts.ServiceName != "" {
				listOpts = append(listOpts, client.MatchingLabels{discoveryv1.LabelServiceName: opts.ServiceName})
			}
			if err := mgr.GetClient().List(ctx, &epList, listOpts...); err != nil {
				return "", err
			}
			for _, slice := range epList.Items {
				for _, ep := range slice.Endpoints {
					if ep.TargetRef != nil && ep.TargetRef.Name == leaderPod && len(ep.Addresses) > 0 {
						return net.JoinHostPort(ep.Addresses[0], httpPort), nil
					}
				}
			}
			return "", fmt.Errorf("leader pod %q not found in EndpointSlices", leaderPod)
		}
	}

	if err := (&controller.WebsiteReconciler{
		Client:       mgr.GetClient(),
		Scheme:       mgr.GetScheme(),
		Router:       staticRouter,
		CacheManager: opts.CacheManager,
		ServiceName:  opts.ServiceName,
		ServicePort:  opts.ServicePort,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create Website controller: %w", err)
	}

	routeReconciler := &controller.WebsiteRouteReconciler{
		Client: mgr.GetClient(),
		Router: staticRouter,
	}
	if err := routeReconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create WebsiteRoute controller: %w", err)
	}

	if err := (&controller.WebsiteRevisionReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		CacheManager:      opts.CacheManager,
		Puller:            opts.Puller,
		SyncerClient:      syncer.NewClient(),
		Tracker:           syncTracker,
		Router:            staticRouter,
		SyncEvents:        syncEvents,
		PodName:           opts.PodName,
		OperatorNamespace: opts.OperatorNamespace,
		ServiceName:       opts.ServiceName,
		IsLeader:          isLeader,
		GetLeaderAddress:  getLeaderAddr,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create WebsiteRevision controller: %w", err)
	}

	// Warm caches and populate static routes immediately after cache sync so standby/rolling pods
	// pass /readyz before leader election, then trigger revision evaluation upon gaining leadership.
	if err := mgr.Add(nonLeaderFunc(func(ctx context.Context) error {
		if _, err := mgr.GetCache().GetInformer(ctx, &webappv1alpha1.Website{}); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("unable to sync Website informer: %w", err)
		}
		if _, err := mgr.GetCache().GetInformer(ctx, &webappv1alpha1.WebsiteRevision{}); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("unable to sync WebsiteRevision informer: %w", err)
		}
		if !mgr.GetCache().WaitForCacheSync(ctx) {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("caches failed to sync")
		}

		var websites webappv1alpha1.WebsiteList
		if err := mgr.GetClient().List(ctx, &websites); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("unable to list initial Websites: %w", err)
		}
		for i := range websites.Items {
			routeReconciler.SyncWebsite(ctx, &websites.Items[i])
		}

		ready.Store(true)
		setupLog.Info("Standby caches synced; pod ready to serve traffic")

		select {
		case <-mgr.Elected():
			setupLog.Info("Pod elected as cluster Leader")
			var revs webappv1alpha1.WebsiteRevisionList
			if err := mgr.GetClient().List(ctx, &revs); err == nil {
				for i := range revs.Items {
					rev := &revs.Items[i]
					if rev.Status.Phase == webappv1alpha1.RevisionPhaseRetired {
						continue
					}
					select {
					case syncEvents <- event.GenericEvent{Object: rev}:
					case <-ctx.Done():
						return nil
					}
				}
			}
		case <-ctx.Done():
			return nil
		}

		<-ctx.Done()
		return nil
	})); err != nil {
		return fmt.Errorf("unable to add standby sync runnable to manager: %w", err)
	}

	return nil
}
