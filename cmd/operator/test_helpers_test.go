package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	ctrlcache "sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllertest"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/oci"
)

// heldResourceLock simulates a Kubernetes Lease currently held by an older leader pod
// during a RollingUpdate until release() is called.
type heldResourceLock struct {
	mu       sync.Mutex
	identity string
	held     bool
	record   resourcelock.LeaderElectionRecord
}

func newHeldResourceLock(standbyID, existingLeaderID string) *heldResourceLock {
	now := metav1.NewTime(time.Now())
	return &heldResourceLock{
		identity: standbyID,
		held:     true,
		record: resourcelock.LeaderElectionRecord{
			HolderIdentity:       existingLeaderID,
			LeaseDurationSeconds: 1,
			AcquireTime:          now,
			RenewTime:            now,
			LeaderTransitions:    1,
		},
	}
}

func (l *heldResourceLock) release() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.held = false
	past := metav1.NewTime(time.Now().Add(-1 * time.Hour))
	l.record.HolderIdentity = ""
	l.record.RenewTime = past
}

func (l *heldResourceLock) Get(_ context.Context) (*resourcelock.LeaderElectionRecord, []byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	rec := l.record
	if l.held {
		// Keep RenewTime fresh while the simulated old leader is alive so the standby pod stays blocked.
		rec.RenewTime = metav1.NewTime(time.Now())
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return nil, nil, err
	}
	return &rec, raw, nil
}

func (l *heldResourceLock) Create(_ context.Context, ler resourcelock.LeaderElectionRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		return errors.New("lease already held")
	}
	l.record = ler
	return nil
}

func (l *heldResourceLock) Update(_ context.Context, ler resourcelock.LeaderElectionRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		return errors.New("lease held by another pod")
	}
	l.record = ler
	return nil
}

func (l *heldResourceLock) RecordEvent(_ string) {}

func (l *heldResourceLock) Identity() string {
	return l.identity
}

func (l *heldResourceLock) Describe() string {
	return l.identity
}

// syncFakeInformer wraps controllertest.FakeInformer with a mutex so concurrent
// watch registration and synthetic event injection are race-free under -race.
type syncFakeInformer struct {
	mu           sync.Mutex
	handlerCount int
	*controllertest.FakeInformer
}

func (s *syncFakeInformer) AddEventHandler(handler toolscache.ResourceEventHandler) (toolscache.ResourceEventHandlerRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerCount++
	return s.FakeInformer.AddEventHandler(handler)
}

func (s *syncFakeInformer) AddEventHandlerWithResyncPeriod(handler toolscache.ResourceEventHandler, resyncPeriod time.Duration) (toolscache.ResourceEventHandlerRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerCount++
	return s.FakeInformer.AddEventHandlerWithResyncPeriod(handler, resyncPeriod)
}

func (s *syncFakeInformer) AddEventHandlerWithOptions(handler toolscache.ResourceEventHandler, options toolscache.HandlerOptions) (toolscache.ResourceEventHandlerRegistration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlerCount++
	return s.FakeInformer.AddEventHandlerWithOptions(handler, options)
}

func (s *syncFakeInformer) handlers() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handlerCount
}

func (s *syncFakeInformer) Add(obj metav1.Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.FakeInformer.Add(obj)
}

// syncFakeCache wraps informertest.FakeInformers with a mutex around informer lookup
// and delegates Reader methods to a thread-safe fake client.
type syncFakeCache struct {
	mu sync.Mutex
	*informertest.FakeInformers
	reader    client.Reader
	informers map[schema.GroupVersionKind]*syncFakeInformer
}

func newSyncFakeCache(s *runtime.Scheme, reader client.Reader) *syncFakeCache {
	syncedTrue := true
	return &syncFakeCache{
		FakeInformers: &informertest.FakeInformers{
			Scheme: s,
			Synced: &syncedTrue,
		},
		reader:    reader,
		informers: make(map[schema.GroupVersionKind]*syncFakeInformer),
	}
}

func (c *syncFakeCache) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return c.reader.Get(ctx, key, obj, opts...)
}

func (c *syncFakeCache) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return c.reader.List(ctx, list, opts...)
}

func (c *syncFakeCache) GetInformerForKind(_ context.Context, gvk schema.GroupVersionKind, _ ...ctrlcache.InformerGetOption) (ctrlcache.Informer, error) {
	return c.getOrCreate(gvk), nil
}

func (c *syncFakeCache) GetInformer(_ context.Context, obj client.Object, _ ...ctrlcache.InformerGetOption) (ctrlcache.Informer, error) {
	gvks, _, err := c.Scheme.ObjectKinds(obj)
	if err != nil {
		return nil, err
	}
	return c.getOrCreate(gvks[0]), nil
}

func (c *syncFakeCache) getOrCreate(gvk schema.GroupVersionKind) *syncFakeInformer {
	c.mu.Lock()
	defer c.mu.Unlock()
	if inf, ok := c.informers[gvk]; ok {
		return inf
	}
	inf := &syncFakeInformer{
		FakeInformer: controllertest.NewFakeInformer(controllertest.Synced),
	}
	c.informers[gvk] = inf
	return inf
}

type fakePuller struct{}

func (f *fakePuller) PullAndExtract(_ context.Context, _ string, destDir string, _ []corev1.Secret) (*oci.PullResult, error) {
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, err
	}
	content := []byte("<html><head></head><body>Pulled Static Site</body></html>")
	if err := os.WriteFile(filepath.Join(destDir, "index.html"), content, 0644); err != nil {
		return nil, err
	}
	return &oci.PullResult{
		Digest:       "sha256:fake0123456789",
		UnpackedSize: int64(len(content)),
	}, nil
}

func newTestRESTMapper() meta.RESTMapper {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		webappv1alpha1.GroupVersion,
		networkingv1.SchemeGroupVersion,
		discoveryv1.SchemeGroupVersion,
		corev1.SchemeGroupVersion,
		coordinationv1.SchemeGroupVersion,
	})
	mapper.Add(webappv1alpha1.GroupVersion.WithKind("Website"), meta.RESTScopeNamespace)
	mapper.Add(webappv1alpha1.GroupVersion.WithKind("WebsiteRevision"), meta.RESTScopeNamespace)
	mapper.Add(networkingv1.SchemeGroupVersion.WithKind("Ingress"), meta.RESTScopeNamespace)
	mapper.Add(discoveryv1.SchemeGroupVersion.WithKind("EndpointSlice"), meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Secret"), meta.RESTScopeNamespace)
	mapper.Add(coordinationv1.SchemeGroupVersion.WithKind("Lease"), meta.RESTScopeNamespace)
	return mapper
}

func waitForHTTPStatus(t *testing.T, httpClient *http.Client, url, host string, wantCode int) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var lastErr error
	var lastCode int
	var lastBody string
	for time.Now().Before(deadline) {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatalf("failed to build request: %v", err)
		}
		if host != "" {
			req.Host = host
		}
		resp, err := httpClient.Do(req)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			lastCode = resp.StatusCode
			lastBody = string(b)
			if resp.StatusCode == wantCode {
				return lastBody
			}
			lastErr = nil
		} else {
			lastErr = err
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("GET %s (host=%q) failed: %v", url, host, lastErr)
	}
	t.Fatalf("GET %s (host=%q) returned status %d (body %q), want %d", url, host, lastCode, lastBody, wantCode)
	return ""
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}
