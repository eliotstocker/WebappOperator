package controller

import (
	"context"
	"slices"
	"sync"

	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/server"
)

// WebsiteRouteReconciler performs read-only synchronization of active Website routes
// into the local HTTP router on every replica (including non-leader pods).
// Cluster state mutations remain exclusively in the leader-elected WebsiteReconciler.
type WebsiteRouteReconciler struct {
	client.Client
	Router *server.Router

	mu           sync.Mutex
	websiteHosts map[types.NamespacedName][]string
}

func (r *WebsiteRouteReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var website webappv1alpha1.Website
	if err := r.Get(ctx, req.NamespacedName, &website); err != nil {
		if errors.IsNotFound(err) {
			r.RemoveRoutes(req.NamespacedName, nil)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	r.SyncWebsite(ctx, &website)
	return ctrl.Result{}, nil
}

// SyncWebsite updates the local HTTP router with the website's active revision target
// and removes any previously registered hostnames that were removed from spec.hostnames.
func (r *WebsiteRouteReconciler) SyncWebsite(ctx context.Context, website *webappv1alpha1.Website) {
	if r.Router == nil || website == nil {
		return
	}

	key := types.NamespacedName{Namespace: website.Namespace, Name: website.Name}
	if !website.DeletionTimestamp.IsZero() || website.Status.ActiveRevision == "" {
		r.RemoveRoutes(key, website.Spec.Hostnames)
		return
	}

	target := buildRouteTarget(ctx, r.Client, website)

	var removed []string
	r.mu.Lock()
	if r.websiteHosts == nil {
		r.websiteHosts = make(map[types.NamespacedName][]string)
	}
	for _, oldHost := range r.websiteHosts[key] {
		if !slices.Contains(website.Spec.Hostnames, oldHost) {
			removed = append(removed, oldHost)
		}
	}
	r.websiteHosts[key] = append([]string(nil), website.Spec.Hostnames...)
	r.mu.Unlock()

	if len(removed) > 0 {
		r.Router.RemoveWebsiteRoutes(removed)
	}
	r.Router.SetWebsiteRoutes(website.Spec.Hostnames, target)
}

// RemoveRoutes unregisters any hostnames tracked for the given Website key plus any extraHosts.
func (r *WebsiteRouteReconciler) RemoveRoutes(key types.NamespacedName, extraHosts []string) {
	if r.Router == nil {
		return
	}

	r.mu.Lock()
	prev := r.websiteHosts[key]
	delete(r.websiteHosts, key)
	r.mu.Unlock()

	toRemove := make([]string, 0, len(prev)+len(extraHosts))
	for _, h := range prev {
		if !slices.Contains(toRemove, h) {
			toRemove = append(toRemove, h)
		}
	}
	for _, h := range extraHosts {
		if !slices.Contains(toRemove, h) {
			toRemove = append(toRemove, h)
		}
	}
	if len(toRemove) > 0 {
		r.Router.RemoveWebsiteRoutes(toRemove)
	}
}

// SetupWithManager registers the read-only route syncer to run on all replicas regardless of leadership.
func (r *WebsiteRouteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	needLeaderElection := false
	return ctrl.NewControllerManagedBy(mgr).
		Named("website_route").
		For(&webappv1alpha1.Website{}).
		WithOptions(ctrlcontroller.Options{
			NeedLeaderElection: &needLeaderElection,
		}).
		Complete(r)
}

// buildRouteTarget constructs the active serving RouteTarget for a Website, preferring the immutable
// active WebsiteRevision spec so in-flight websites keep serving their promoted configuration while
// newer revisions are still prewarming.
func buildRouteTarget(ctx context.Context, c client.Reader, website *webappv1alpha1.Website) server.RouteTarget {
	image := website.Status.ActiveImage
	env := website.Spec.Env
	inj := website.Spec.Injection

	if c != nil && website.Status.ActiveRevision != "" {
		var rev webappv1alpha1.WebsiteRevision
		if err := c.Get(ctx, client.ObjectKey{Namespace: website.Namespace, Name: website.Status.ActiveRevision}, &rev); err == nil {
			if rev.Spec.Image != "" {
				image = rev.Spec.Image
			}
			env = rev.Spec.Env
			inj = rev.Spec.Injection
		}
	}

	return newRouteTarget(website, website.Status.ActiveRevision, image, env, inj)
}

func newRouteTarget(website *webappv1alpha1.Website, revName, image string, env map[string]string, inj webappv1alpha1.InjectionSpec) server.RouteTarget {
	return server.RouteTarget{
		Namespace:           website.Namespace,
		WebsiteName:         website.Name,
		RevisionName:        revName,
		Image:               image,
		Env:                 env,
		InjectionMode:       string(inj.Mode),
		ConfigPath:          inj.Path,
		VersionPath:         inj.GetVersionPath(),
		DisablePolling:      !inj.IsVersionPollingEnabled(),
		PollIntervalSeconds: inj.GetPollIntervalSeconds(),
		Security:            website.Spec.Security,
		BotPage:             website.Spec.BotPage,
	}
}
