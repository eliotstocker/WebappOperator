package main

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/cache"
	"github.com/eliotstocker/webapp-operator/internal/controller"
	"github.com/eliotstocker/webapp-operator/internal/oci"
	"github.com/eliotstocker/webapp-operator/internal/server"
	"github.com/eliotstocker/webapp-operator/internal/syncer"
)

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

	if err := mgr.Add(newHTTPServer(opts.HTTPAddr, opts.Listener, &ready, syncTracker, staticRouter)); err != nil {
		return fmt.Errorf("unable to add HTTP server to manager: %w", err)
	}

	getLeaderAddr := opts.GetLeaderAddress
	if getLeaderAddr == nil {
		getLeaderAddr = newLeaderAddressResolver(
			mgr.GetClient(),
			opts.OperatorNamespace,
			opts.ServiceName,
			parseHTTPPort(opts.HTTPAddr),
		)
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
		IsLeader:          leaderCheck(mgr, opts.EnableLeaderElection),
		GetLeaderAddress:  getLeaderAddr,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("unable to create WebsiteRevision controller: %w", err)
	}

	if err := mgr.Add(&standbySyncRunnable{
		mgr:        mgr,
		routes:     routeReconciler,
		ready:      &ready,
		syncEvents: syncEvents,
	}); err != nil {
		return fmt.Errorf("unable to add standby sync runnable to manager: %w", err)
	}

	return nil
}
