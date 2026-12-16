package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/cache"
	"github.com/eliotstocker/webapp-operator/internal/server"
)

func TestWebsiteRouteReconcilerSyncsAndRemovesWithoutMutations(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = webappv1alpha1.AddToScheme(scheme)

	cacheDir := t.TempDir()
	cacheMgr, err := cache.NewDiskManager(cacheDir)
	if err != nil {
		t.Fatalf("failed to init disk manager: %v", err)
	}
	revDir := cacheMgr.RevisionDir("default", "route-site", "route-site-rev1")
	if err := os.MkdirAll(revDir, 0755); err != nil {
		t.Fatalf("failed to create rev dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(revDir, "index.html"), []byte("<html><head></head><body>Standby Ready</body></html>"), 0644); err != nil {
		t.Fatalf("failed to write index.html: %v", err)
	}

	website := &webappv1alpha1.Website{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "route-site",
			Namespace: "default",
		},
		Spec: webappv1alpha1.WebsiteSpec{
			Image:     "ghcr.io/org/route-site:v2.0.0",
			Hostnames: []string{"standby.example.com"},
			Env:       map[string]string{"ENV_KEY": "pending-v2"},
			Injection: webappv1alpha1.InjectionSpec{Mode: webappv1alpha1.InjectionModeEndpoint, Path: "/_config.js"},
		},
		Status: webappv1alpha1.WebsiteStatus{
			ActiveRevision: "route-site-rev1",
			ActiveImage:    "ghcr.io/org/route-site:v1.0.0",
			Phase:          webappv1alpha1.WebsitePhaseReady,
		},
	}

	activeRev := &webappv1alpha1.WebsiteRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "route-site-rev1",
			Namespace: "default",
		},
		Spec: webappv1alpha1.WebsiteRevisionSpec{
			WebsiteName: "route-site",
			Image:       "ghcr.io/org/route-site:v1.0.0",
			Env:         map[string]string{"ENV_KEY": "active-v1"},
			Injection:   webappv1alpha1.InjectionSpec{Mode: webappv1alpha1.InjectionModeEndpoint, Path: "/_config.js"},
		},
	}

	fakeClient := clientfake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(website, activeRev).
		WithStatusSubresource(&webappv1alpha1.Website{}, &webappv1alpha1.WebsiteRevision{}).
		Build()

	router := server.NewRouter(cacheMgr)
	reconciler := &WebsiteRouteReconciler{
		Client: fakeClient,
		Router: router,
	}

	ctx := context.Background()
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "route-site"}}

	if _, err := reconciler.Reconcile(ctx, req); err != nil {
		t.Fatalf("route reconcile failed: %v", err)
	}

	// Verify active WebsiteRevision snapshot is served instead of newer Website.Spec
	httpReq := httptest.NewRequest(http.MethodGet, "/_config.js", nil)
	httpReq.Host = "standby.example.com"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "active-v1") {
		t.Fatalf("expected 200 with active-v1 env, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify standby route reconciler did not mutate Website (no finalizer added, no new revision created)
	var latestWebsite webappv1alpha1.Website
	if err := fakeClient.Get(ctx, req.NamespacedName, &latestWebsite); err != nil {
		t.Fatalf("failed to get website: %v", err)
	}
	if len(latestWebsite.Finalizers) != 0 {
		t.Errorf("expected no finalizers from read-only reconciler, got %v", latestWebsite.Finalizers)
	}
	var revList webappv1alpha1.WebsiteRevisionList
	if err := fakeClient.List(ctx, &revList); err != nil {
		t.Fatalf("failed to list revisions: %v", err)
	}
	if len(revList.Items) != 1 {
		t.Errorf("expected no new WebsiteRevision created, got %d", len(revList.Items))
	}

	// Verify fallback to Website.Spec when active WebsiteRevision is missing
	if err := fakeClient.Delete(ctx, activeRev); err != nil {
		t.Fatalf("failed to delete active revision: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx, req); err != nil {
		t.Fatalf("fallback reconcile failed: %v", err)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pending-v2") {
		t.Fatalf("expected fallback to Website.Spec env pending-v2, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify hostname change removes old host and registers new host
	latestWebsite.Spec.Hostnames = []string{"new-standby.example.com"}
	if err := fakeClient.Update(ctx, &latestWebsite); err != nil {
		t.Fatalf("failed to update hostnames: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx, req); err != nil {
		t.Fatalf("hostname update reconcile failed: %v", err)
	}

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 for removed hostname, got %d", rec.Code)
	}

	newReq := httptest.NewRequest(http.MethodGet, "/", nil)
	newReq.Host = "new-standby.example.com"
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, newReq)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for updated hostname, got %d", rec.Code)
	}

	// Verify DeletionTimestamp clears routes
	now := metav1.Now()
	latestWebsite.Finalizers = []string{websiteFinalizer}
	latestWebsite.DeletionTimestamp = &now
	reconciler.SyncWebsite(ctx, &latestWebsite)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, newReq)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 after DeletionTimestamp sync, got %d", rec.Code)
	}

	// Re-register and verify NotFound clears routes
	latestWebsite.DeletionTimestamp = nil
	reconciler.SyncWebsite(ctx, &latestWebsite)
	if err := fakeClient.Delete(ctx, &latestWebsite); err != nil {
		t.Fatalf("failed to delete website: %v", err)
	}
	if _, err := reconciler.Reconcile(ctx, req); err != nil {
		t.Fatalf("NotFound reconcile failed: %v", err)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, newReq)
	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404 after NotFound reconcile, got %d", rec.Code)
	}
}
