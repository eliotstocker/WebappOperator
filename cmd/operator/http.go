package main

import (
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// newHTTPServer builds the unified HTTP server runnable with OnlyServeWhenLeader=false so
// controller-runtime starts it in runnables.HTTPServers immediately without waiting for leadership.
func newHTTPServer(addr string, ln net.Listener, ready *atomic.Bool, syncTracker, staticRouter http.Handler) *manager.Server {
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

	shutdownTimeout := 10 * time.Second
	return &manager.Server{
		Name: "http",
		Server: &http.Server{
			Addr:    addr,
			Handler: rootMux,
		},
		Listener:            ln,
		OnlyServeWhenLeader: false,
		ShutdownTimeout:     &shutdownTimeout,
	}
}
