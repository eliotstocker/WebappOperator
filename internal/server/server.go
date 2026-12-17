// Package server implements the HTTP static file server, host routing, config injection, and SPA fallback.
package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
	"github.com/eliotstocker/webapp-operator/internal/cache"
	"github.com/eliotstocker/webapp-operator/internal/injection"
)

// RouteTarget holds the active serving parameters for a website.
type RouteTarget struct {
	Namespace           string
	WebsiteName         string
	RevisionName        string
	Image               string
	Env                 map[string]string
	InjectionMode       string
	ConfigPath          string
	VersionPath         string
	DisablePolling      bool
	PollIntervalSeconds int32
	Security            *webappv1alpha1.SecuritySpec
	compiledSecurity    *CompiledSecurity
	BotPage             *webappv1alpha1.BotPageSpec
	compiledBotPage     *CompiledBotPage
}

// EffectivePollInterval returns the effective polling interval in seconds.
// It defaults to 30 seconds unless explicitly disabled.
func (t *RouteTarget) EffectivePollInterval() int32 {
	if t.DisablePolling {
		return 0
	}
	if t.PollIntervalSeconds > 0 {
		return t.PollIntervalSeconds
	}
	return 30
}

// EffectiveVersionPath returns the configured version endpoint path, defaulting to "/_version".
func (t *RouteTarget) EffectiveVersionPath() string {
	return injection.CleanVersionPath(t.VersionPath)
}

// Router maintains the mapping from Host header to RouteTarget.
type Router struct {
	mu           sync.RWMutex
	hosts        map[string]RouteTarget
	cacheManager cache.Manager
}

// NewRouter creates a new HTTP router backed by the local cache.
func NewRouter(cm cache.Manager) *Router {
	return &Router{
		hosts:        make(map[string]RouteTarget),
		cacheManager: cm,
	}
}

// SetWebsiteRoutes registers or updates all hostnames for a specific website.
func (rt *Router) SetWebsiteRoutes(hostnames []string, target RouteTarget) {
	target.compiledSecurity = CompileSecurity(target.Security)
	target.compiledBotPage = CompileBotPage(target.BotPage)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, host := range hostnames {
		rt.hosts[host] = target
	}
}

// RemoveWebsiteRoutes unregisters all hostnames for a specific website.
func (rt *Router) RemoveWebsiteRoutes(hostnames []string) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, host := range hostnames {
		delete(rt.hosts, host)
	}
}

// ServeHTTP handles static file serving, config injection, and SPA fallback.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := stripPort(r.Host)
	target, exists := rt.lookupHost(host)
	if !exists {
		http.Error(w, fmt.Sprintf("no website configured for host %q", host), http.StatusNotFound)
		return
	}

	if isEndpointConfigMode(target.InjectionMode) && r.URL.Path == injection.CleanPath(target.ConfigPath) {
		rt.serveConfigJS(w, target)
		return
	}

	if r.URL.Path == target.EffectiveVersionPath() {
		rt.serveVersion(w, target)
		return
	}

	dir := rt.cacheManager.RevisionDir(target.Namespace, target.WebsiteName, target.RevisionName)
	if !rt.cacheManager.IsCached(target.Namespace, target.WebsiteName, target.RevisionName) {
		http.Error(w, "revision assets not yet warmed on this replica", http.StatusServiceUnavailable)
		return
	}

	relPath := strings.TrimPrefix(filepath.Clean(r.URL.Path), "/")
	filePath := filepath.Join(dir, relPath)
	if stat, err := os.Stat(filePath); err == nil && !stat.IsDir() {
		serveStaticFile(w, r, target, filePath, relPath)
		return
	}

	if serveBotPage(w, r, target, dir) {
		return
	}

	serveIndexHTML(w, target, dir)
}

func stripPort(host string) string {
	if colonIdx := strings.IndexByte(host, ':'); colonIdx != -1 {
		return host[:colonIdx]
	}
	return host
}

func (rt *Router) lookupHost(host string) (RouteTarget, bool) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	target, exists := rt.hosts[host]
	return target, exists
}

func isEndpointConfigMode(mode string) bool {
	return mode == "endpoint" || mode == "both" || mode == ""
}

func (rt *Router) serveConfigJS(w http.ResponseWriter, target RouteTarget) {
	js, err := injection.GenerateConfigJS(target.Env, target.RevisionName, target.EffectivePollInterval(), target.EffectiveVersionPath())
	if err != nil {
		http.Error(w, "failed to generate runtime config", http.StatusInternalServerError)
		return
	}
	target.compiledSecurity.Apply(w, "")
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(js)
}

func (rt *Router) serveVersion(w http.ResponseWriter, target RouteTarget) {
	target.compiledSecurity.Apply(w, "")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"version": target.RevisionName,
		"image":   target.Image,
	})
}

func serveStaticFile(w http.ResponseWriter, r *http.Request, target RouteTarget, filePath, relPath string) {
	target.compiledSecurity.Apply(w, "")
	if strings.HasPrefix(relPath, "assets/") || isImmutableAsset(relPath) {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	}
	http.ServeFile(w, r, filePath)
}

func serveBotPage(w http.ResponseWriter, r *http.Request, target RouteTarget, dir string) bool {
	if target.compiledBotPage == nil || !target.compiledBotPage.IsBot(r.UserAgent()) {
		return false
	}
	botPath := filepath.Join(dir, target.compiledBotPage.File())
	botBytes, err := os.ReadFile(botPath)
	if err != nil {
		return false
	}
	w.Header().Add("Vary", "User-Agent")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(botBytes)
	return true
}

func serveIndexHTML(w http.ResponseWriter, target RouteTarget, dir string) {
	indexPath := filepath.Join(dir, "index.html")
	indexBytes, err := os.ReadFile(indexPath)
	if err != nil {
		http.Error(w, "index.html not found", http.StatusNotFound)
		return
	}

	var inlineScriptHash string
	if target.InjectionMode == "inline" || target.InjectionMode == "both" {
		injected, scriptHash, err := injection.InjectInlineScriptWithHash(indexBytes, target.Env, target.RevisionName, target.EffectivePollInterval(), target.EffectiveVersionPath())
		if err == nil {
			indexBytes = injected
			inlineScriptHash = scriptHash
		}
	}

	target.compiledSecurity.Apply(w, inlineScriptHash)
	if target.compiledBotPage != nil {
		w.Header().Add("Vary", "User-Agent")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexBytes)
}

func isImmutableAsset(path string) bool {
	ext := filepath.Ext(path)
	switch ext {
	case ".js", ".css", ".png", ".jpg", ".jpeg", ".svg", ".webp", ".woff", ".woff2", ".ttf":
		return true
	default:
		return false
	}
}
