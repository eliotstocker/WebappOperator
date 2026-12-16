package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlcache "sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/cache"
	"github.com/eliotstocker/webapp-operator/internal/syncer"
)

func TestRollingUpdateStandbyReadyAndFailover(t *testing.T) {
	cacheDir := t.TempDir()
	cacheMgr, err := cache.NewDiskManager(cacheDir)
	if err != nil {
		t.Fatalf("failed to init disk manager: %v", err)
	}

	// Pre-populate cached assets for the already-active website.
	activeRevDir := cacheMgr.RevisionDir("default", "active-site", "active-site-rev1")
	if err := os.MkdirAll(activeRevDir, 0755); err != nil {
		t.Fatalf("failed to create active rev dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(activeRevDir, "index.html"), []byte("<html><head></head><body>Active Standby</body></html>"), 0644); err != nil {
		t.Fatalf("failed to write active index.html: %v", err)
	}

	activeSite := &webappv1alpha1.Website{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "active-site",
			Namespace:  "default",
			Finalizers: []string{"webapp.io/finalizer"},
		},
		Spec: webappv1alpha1.WebsiteSpec{
			Image:     "ghcr.io/org/active:v1",
			Hostnames: []string{"active.example.com"},
		},
		Status: webappv1alpha1.WebsiteStatus{
			ActiveRevision: "active-site-rev1",
			ActiveImage:    "ghcr.io/org/active:v1",
			Phase:          webappv1alpha1.WebsitePhaseReady,
		},
	}

	activeRev := &webappv1alpha1.WebsiteRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "active-site-rev1",
			Namespace: "default",
		},
		Spec: webappv1alpha1.WebsiteRevisionSpec{
			WebsiteName: "active-site",
			Image:       "ghcr.io/org/active:v1",
		},
		Status: webappv1alpha1.WebsiteRevisionStatus{
			Phase: webappv1alpha1.RevisionPhaseActive,
		},
	}

	pendingSite := &webappv1alpha1.Website{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pending-site",
			Namespace: "default",
		},
		Spec: webappv1alpha1.WebsiteSpec{
			Image:     "ghcr.io/org/pending:v1",
			Hostnames: []string{"pending.example.com"},
		},
	}

	pendingRev := &webappv1alpha1.WebsiteRevision{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "pending-site-rev1",
			Namespace: "default",
		},
		Spec: webappv1alpha1.WebsiteRevisionSpec{
			WebsiteName: "pending-site",
			Image:       "ghcr.io/org/pending:v1",
		},
		Status: webappv1alpha1.WebsiteRevisionStatus{
			Phase: webappv1alpha1.RevisionPhasePending,
		},
	}

	readyTrue := true
	epSlice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "webapp-operator-slice",
			Namespace: "default",
			Labels:    map[string]string{discoveryv1.LabelServiceName: "webapp-operator"},
		},
		Endpoints: []discoveryv1.Endpoint{
			{
				TargetRef:  &corev1.ObjectReference{Kind: "Pod", Name: "standby-pod-2"},
				Conditions: discoveryv1.EndpointConditions{Ready: &readyTrue},
			},
		},
	}

	fakeClient := clientfake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(activeSite, activeRev, pendingSite, pendingRev, epSlice).
		WithStatusSubresource(&webappv1alpha1.Website{}, &webappv1alpha1.WebsiteRevision{}).
		Build()

	fakeCache := newSyncFakeCache(scheme, fakeClient)
	lock := newHeldResourceLock("standby-pod-2_uuid", "existing-leader-pod_12345")

	leaseDuration := 500 * time.Millisecond
	renewDeadline := 300 * time.Millisecond
	retryPeriod := 50 * time.Millisecond
	skipNameValidation := true

	mgr, err := ctrl.NewManager(&rest.Config{Host: "http://127.0.0.1:0"}, ctrl.Options{
		Scheme:                              scheme,
		Metrics:                             metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress:              "0",
		LeaderElection:                      true,
		LeaderElectionID:                    leaderElectionID,
		LeaderElectionNamespace:             "default",
		LeaderElectionReleaseOnCancel:       true,
		LeaderElectionResourceLockInterface: lock,
		LeaseDuration:                       &leaseDuration,
		RenewDeadline:                       &renewDeadline,
		RetryPeriod:                         &retryPeriod,
		Controller: config.Controller{
			SkipNameValidation: &skipNameValidation,
		},
		MapperProvider: func(_ *rest.Config, _ *http.Client) (meta.RESTMapper, error) {
			return newTestRESTMapper(), nil
		},
		NewCache: func(_ *rest.Config, _ ctrlcache.Options) (ctrlcache.Cache, error) {
			return fakeCache, nil
		},
		NewClient: func(_ *rest.Config, _ client.Options) (client.Client, error) {
			return fakeClient, nil
		},
	})
	if err != nil {
		t.Fatalf("failed to create manager: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind listener: %v", err)
	}
	baseURL := "http://" + ln.Addr().String()

	leaderTracker := syncer.NewTracker()
	leaderServer := httptest.NewServer(leaderTracker)
	defer leaderServer.Close()

	if err := setupOperator(mgr, operatorOptions{
		HTTPAddr:             ln.Addr().String(),
		Listener:             ln,
		CacheManager:         cacheMgr,
		Puller:               &fakePuller{},
		ServiceName:          "webapp-operator",
		ServicePort:          80,
		OperatorNamespace:    "default",
		PodName:              "standby-pod-2",
		EnableLeaderElection: true,
		GetLeaderAddress: func(_ context.Context) (string, error) {
			return leaderServer.Listener.Addr().String(), nil
		},
	}); err != nil {
		t.Fatalf("setupOperator failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgrErrCh := make(chan error, 1)
	go func() {
		mgrErrCh <- mgr.Start(ctx)
	}()

	httpClient := &http.Client{Timeout: 2 * time.Second}

	// 1 & 2. Standby pod binds HTTP immediately and passes /healthz and /readyz without leadership.
	waitForHTTPStatus(t, httpClient, baseURL+"/healthz", "", http.StatusOK)
	waitForHTTPStatus(t, httpClient, baseURL+"/readyz", "", http.StatusOK)

	select {
	case <-mgr.Elected():
		t.Fatalf("expected standby pod NOT to hold leader lease before release")
	default:
	}

	// 3. Standby pod serves static content for already-active Websites.
	body := waitForHTTPStatus(t, httpClient, baseURL+"/", "active.example.com", http.StatusOK)
	if !strings.Contains(body, "Active Standby") {
		t.Fatalf("expected Active Standby body, got %q", body)
	}

	// 4. Leader-only WebsiteReconciler must NOT mutate pending-site while lease is held elsewhere.
	var latestPendingSite webappv1alpha1.Website
	if err := fakeClient.Get(ctx, client.ObjectKeyFromObject(pendingSite), &latestPendingSite); err != nil {
		t.Fatalf("failed to get pending-site: %v", err)
	}
	if len(latestPendingSite.Finalizers) != 0 {
		t.Fatalf("expected no finalizer on pending-site while standby, got %v", latestPendingSite.Finalizers)
	}
	var initialRevs webappv1alpha1.WebsiteRevisionList
	if err := fakeClient.List(ctx, &initialRevs); err != nil {
		t.Fatalf("failed to list revisions: %v", err)
	}
	if len(initialRevs.Items) != 2 {
		t.Fatalf("expected no new WebsiteRevision while standby, got %d", len(initialRevs.Items))
	}

	// 5. Standby pod caches pending-site-rev1 and notifies leader without mutating revision status.
	revInf := fakeCache.getOrCreate(webappv1alpha1.GroupVersion.WithKind("WebsiteRevision"))
	waitUntil(t, 5*time.Second, "WebsiteRevisionReconciler watch handler to register", func() bool {
		return revInf.handlers() >= 1
	})
	revInf.Add(pendingRev)

	waitUntil(t, 5*time.Second, "standby pod to cache pending-site-rev1 and notify leader", func() bool {
		if !cacheMgr.IsCached("default", "pending-site", "pending-site-rev1") {
			return false
		}
		pods := leaderTracker.GetReadyPods("default", "pending-site-rev1")
		return len(pods) == 1 && pods[0] == "standby-pod-2"
	})

	var standbyRev webappv1alpha1.WebsiteRevision
	if err := fakeClient.Get(ctx, client.ObjectKeyFromObject(pendingRev), &standbyRev); err != nil {
		t.Fatalf("failed to get pending-site-rev1: %v", err)
	}
	if standbyRev.Status.Phase != webappv1alpha1.RevisionPhasePending {
		t.Fatalf("expected standby pod NOT to mutate WebsiteRevision status, got %s", standbyRev.Status.Phase)
	}

	// 6. Simulate old leader terminating during RollingUpdate; standby pod acquires leadership.
	lock.release()
	select {
	case <-mgr.Elected():
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for standby pod to win leader election after lease release")
	}

	// 7. Leader-only WebsiteReconciler now starts and reconciles pending-site on watch event.
	webInf := fakeCache.getOrCreate(webappv1alpha1.GroupVersion.WithKind("Website"))
	waitUntil(t, 5*time.Second, "leader WebsiteReconciler watch handler to register", func() bool {
		return webInf.handlers() >= 2
	})
	webInf.Add(pendingSite)

	waitUntil(t, 5*time.Second, "leader to add finalizer and create child WebsiteRevision for pending-site", func() bool {
		var w webappv1alpha1.Website
		if err := fakeClient.Get(ctx, client.ObjectKeyFromObject(pendingSite), &w); err != nil {
			return false
		}
		if len(w.Finalizers) == 0 {
			return false
		}
		var revs webappv1alpha1.WebsiteRevisionList
		if err := fakeClient.List(ctx, &revs); err != nil {
			return false
		}
		return len(revs.Items) >= 3
	})

	// 8. Newly elected leader automatically evaluates pending-site-rev1 and transitions it to Active.
	waitUntil(t, 5*time.Second, "newly elected leader to promote pending-site-rev1 to Active", func() bool {
		var rev webappv1alpha1.WebsiteRevision
		if err := fakeClient.Get(ctx, client.ObjectKeyFromObject(pendingRev), &rev); err != nil {
			return false
		}
		return rev.Status.Phase == webappv1alpha1.RevisionPhaseActive
	})

	// Verify clean manager shutdown.
	cancel()
	select {
	case err := <-mgrErrCh:
		if err != nil {
			t.Fatalf("manager returned error on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for manager shutdown")
	}
}
