package main

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync/atomic"

	coordinationv1 "k8s.io/api/coordination/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/controller"
)

const leaderElectionID = "webapp-operator-leader.webapp.io"

func leaderCheck(mgr ctrl.Manager, enabled bool) func() bool {
	return func() bool {
		if !enabled {
			return true
		}
		select {
		case <-mgr.Elected():
			return true
		default:
			return false
		}
	}
}

func parseHTTPPort(addr string) string {
	if _, port, err := net.SplitHostPort(addr); err == nil && port != "" {
		return port
	}
	return "8080"
}

func newLeaderAddressResolver(reader client.Reader, namespace, serviceName, httpPort string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		var lease coordinationv1.Lease
		if err := reader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: leaderElectionID}, &lease); err != nil {
			return "", err
		}
		if lease.Spec.HolderIdentity == nil {
			return "", fmt.Errorf("no leader elected")
		}
		leaderPod := strings.Split(*lease.Spec.HolderIdentity, "_")[0]

		var epList discoveryv1.EndpointSliceList
		listOpts := []client.ListOption{client.InNamespace(namespace)}
		if serviceName != "" {
			listOpts = append(listOpts, client.MatchingLabels{discoveryv1.LabelServiceName: serviceName})
		}
		if err := reader.List(ctx, &epList, listOpts...); err != nil {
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

// standbySyncRunnable warms CRD informers and populates initial routes before leader election so
// standby pods pass /readyz immediately, then wakes revision reconciliation when elected leader.
type standbySyncRunnable struct {
	mgr        ctrl.Manager
	routes     *controller.WebsiteRouteReconciler
	ready      *atomic.Bool
	syncEvents chan<- event.GenericEvent
}

func (*standbySyncRunnable) NeedLeaderElection() bool {
	return false
}

func (r *standbySyncRunnable) Start(ctx context.Context) error {
	if err := r.syncCachesAndRoutes(ctx); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}

	r.ready.Store(true)
	setupLog.Info("Standby caches synced; pod ready to serve traffic")

	select {
	case <-r.mgr.Elected():
		setupLog.Info("Pod elected as cluster Leader")
		if err := r.enqueueLeaderRevisions(ctx); err != nil {
			return nil
		}
	case <-ctx.Done():
		return nil
	}

	<-ctx.Done()
	return nil
}

func (r *standbySyncRunnable) syncCachesAndRoutes(ctx context.Context) error {
	if _, err := r.mgr.GetCache().GetInformer(ctx, &webappv1alpha1.Website{}); err != nil {
		return fmt.Errorf("unable to sync Website informer: %w", err)
	}
	if _, err := r.mgr.GetCache().GetInformer(ctx, &webappv1alpha1.WebsiteRevision{}); err != nil {
		return fmt.Errorf("unable to sync WebsiteRevision informer: %w", err)
	}
	if !r.mgr.GetCache().WaitForCacheSync(ctx) {
		return fmt.Errorf("caches failed to sync")
	}

	var websites webappv1alpha1.WebsiteList
	if err := r.mgr.GetClient().List(ctx, &websites); err != nil {
		return fmt.Errorf("unable to list initial Websites: %w", err)
	}
	for i := range websites.Items {
		r.routes.SyncWebsite(ctx, &websites.Items[i])
	}
	return nil
}

func (r *standbySyncRunnable) enqueueLeaderRevisions(ctx context.Context) error {
	var revs webappv1alpha1.WebsiteRevisionList
	if err := r.mgr.GetClient().List(ctx, &revs); err != nil {
		return nil
	}
	for i := range revs.Items {
		rev := &revs.Items[i]
		if rev.Status.Phase == webappv1alpha1.RevisionPhaseRetired {
			continue
		}
		select {
		case r.syncEvents <- event.GenericEvent{Object: rev}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
