package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
)

type headerPair struct {
	key   string
	value string
}

// CompiledSecurity holds precomputed HTTP security headers for a Website route
// to avoid per-request allocations during static file serving.
type CompiledSecurity struct {
	staticHeaders []headerPair
	cspHeaderName string
	cspValue      string
}

type securityConfig struct {
	contentTypeOptions bool
	frameOptions       string
	referrerPolicy     string
	coop               string
	corp               string
	coep               string
	xssProtection      bool

	hstsEnabled           bool
	hstsMaxAge            int32
	hstsIncludeSubDomains bool
	hstsPreload           bool

	perms map[string][]string

	cspEnabled    bool
	cspReportOnly bool
	cspRaw        string
	cspDirs       *webappv1alpha1.CSPDirectives
}

// CompileSecurity resolves presets, structured directives, and overrides into
// a precomputed header set. Returns nil if spec is nil.
func CompileSecurity(spec *webappv1alpha1.SecuritySpec) *CompiledSecurity {
	if spec == nil {
		return nil
	}

	cfg := securityConfig{
		hstsMaxAge: 31536000,
		perms:      make(map[string][]string),
	}

	applyPreset(&cfg, spec.Preset)
	applyOverrides(&cfg, spec)
	return compileHeaders(&cfg, spec.CustomHeaders)
}

// Apply writes the compiled security headers onto the HTTP response.
// When inlineScriptHash is non-empty (from inline env injection), it is appended to
// the script-src CSP directive so the injected <script id="__ENV__"> remains permitted.
func (cs *CompiledSecurity) Apply(w http.ResponseWriter, inlineScriptHash string) {
	if cs == nil {
		return
	}
	h := w.Header()
	for _, pair := range cs.staticHeaders {
		h.Set(pair.key, pair.value)
	}
	if cs.cspHeaderName != "" && cs.cspValue != "" {
		val := cs.cspValue
		if inlineScriptHash != "" {
			val = appendCSPScriptHash(val, inlineScriptHash)
		}
		h.Set(cs.cspHeaderName, val)
	}
}

func applyPreset(cfg *securityConfig, preset webappv1alpha1.SecurityPreset) {
	switch preset {
	case webappv1alpha1.SecurityPresetStandard:
		cfg.contentTypeOptions = true
		cfg.frameOptions = "DENY"
		cfg.referrerPolicy = "strict-origin-when-cross-origin"
		cfg.coop = "same-origin-allow-popups"
		cfg.xssProtection = true
		for _, feature := range []string{"camera", "microphone", "geolocation", "payment", "usb"} {
			cfg.perms[feature] = []string{}
		}
	case webappv1alpha1.SecurityPresetStrict:
		cfg.contentTypeOptions = true
		cfg.frameOptions = "DENY"
		cfg.referrerPolicy = "strict-origin-when-cross-origin"
		cfg.coop = "same-origin"
		cfg.corp = "same-origin"
		cfg.coep = "credentialless"
		cfg.xssProtection = true
		cfg.hstsEnabled = true
		for _, feature := range []string{"camera", "microphone", "geolocation", "payment", "usb", "fullscreen", "display-capture"} {
			cfg.perms[feature] = []string{}
		}
		cfg.cspEnabled = true
		cfg.cspDirs = defaultStrictCSPDirectives()
	}
}

func applyOverrides(cfg *securityConfig, spec *webappv1alpha1.SecuritySpec) {
	if spec.ContentTypeOptions != nil {
		cfg.contentTypeOptions = *spec.ContentTypeOptions
	}
	if spec.FrameOptions != "" {
		cfg.frameOptions = resolveDisabled(spec.FrameOptions)
	}
	if spec.ReferrerPolicy != "" {
		cfg.referrerPolicy = resolveDisabled(spec.ReferrerPolicy)
	}
	if spec.COOP != "" {
		cfg.coop = resolveDisabled(spec.COOP)
	}
	if spec.CORP != "" {
		cfg.corp = resolveDisabled(spec.CORP)
	}
	if spec.COEP != "" {
		cfg.coep = resolveDisabled(spec.COEP)
	}
	if spec.XSSProtection != nil {
		cfg.xssProtection = *spec.XSSProtection
	}
	if spec.HSTS != nil {
		applyHSTS(cfg, spec.HSTS)
	}
	if spec.PermissionsPolicy != nil {
		mergePermissionsPolicy(cfg.perms, spec.PermissionsPolicy)
	}
	if spec.CSP != nil {
		applyCSP(cfg, spec.CSP)
	}
}

func applyHSTS(cfg *securityConfig, hsts *webappv1alpha1.HSTSSpec) {
	if hsts.Enabled != nil {
		cfg.hstsEnabled = *hsts.Enabled
	} else {
		cfg.hstsEnabled = true
	}
	if hsts.MaxAge != nil {
		cfg.hstsMaxAge = *hsts.MaxAge
	}
	cfg.hstsIncludeSubDomains = hsts.IncludeSubDomains
	cfg.hstsPreload = hsts.Preload
}

func applyCSP(cfg *securityConfig, csp *webappv1alpha1.CSPSpec) {
	cfg.cspReportOnly = csp.ReportOnly
	if csp.Enabled != nil {
		cfg.cspEnabled = *csp.Enabled
	} else if csp.Raw != "" || csp.Directives != nil {
		cfg.cspEnabled = true
	}
	if csp.Raw != "" {
		cfg.cspRaw = csp.Raw
	} else if csp.Directives != nil {
		cfg.cspDirs = csp.Directives
	}
}

func compileHeaders(cfg *securityConfig, customHeaders map[string]string) *CompiledSecurity {
	headers := make(map[string]string)
	if cfg.contentTypeOptions {
		headers["X-Content-Type-Options"] = "nosniff"
	}
	if cfg.frameOptions != "" {
		headers["X-Frame-Options"] = cfg.frameOptions
	}
	if cfg.referrerPolicy != "" {
		headers["Referrer-Policy"] = cfg.referrerPolicy
	}
	if cfg.coop != "" {
		headers["Cross-Origin-Opener-Policy"] = cfg.coop
	}
	if cfg.corp != "" {
		headers["Cross-Origin-Resource-Policy"] = cfg.corp
	}
	if cfg.coep != "" {
		headers["Cross-Origin-Embedder-Policy"] = cfg.coep
	}
	if cfg.xssProtection {
		headers["X-XSS-Protection"] = "0"
	}
	if cfg.hstsEnabled {
		headers["Strict-Transport-Security"] = formatHSTS(cfg.hstsMaxAge, cfg.hstsIncludeSubDomains, cfg.hstsPreload)
	}
	if len(cfg.perms) > 0 {
		headers["Permissions-Policy"] = formatPermissionsPolicy(cfg.perms)
	}

	var cspHeaderName, cspValue string
	if cfg.cspEnabled {
		cspHeaderName = "Content-Security-Policy"
		if cfg.cspReportOnly {
			cspHeaderName = "Content-Security-Policy-Report-Only"
		}
		if cfg.cspRaw != "" {
			cspValue = cfg.cspRaw
		} else if cfg.cspDirs != nil {
			cspValue = formatCSPDirectives(cfg.cspDirs)
		}
	}

	// Custom headers act as an escape hatch and can override computed headers.
	for k, v := range customHeaders {
		canon := http.CanonicalHeaderKey(k)
		if canon == "Content-Security-Policy" || canon == "Content-Security-Policy-Report-Only" {
			cspHeaderName = canon
			cspValue = v
			continue
		}
		headers[canon] = v
	}

	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	static := make([]headerPair, 0, len(keys))
	for _, k := range keys {
		static = append(static, headerPair{key: k, value: headers[k]})
	}

	return &CompiledSecurity{
		staticHeaders: static,
		cspHeaderName: cspHeaderName,
		cspValue:      cspValue,
	}
}

func resolveDisabled(val string) string {
	if strings.EqualFold(val, "disabled") {
		return ""
	}
	return val
}

func formatHSTS(maxAge int32, includeSubDomains, preload bool) string {
	parts := []string{fmt.Sprintf("max-age=%d", maxAge)}
	if includeSubDomains {
		parts = append(parts, "includeSubDomains")
	}
	if preload {
		parts = append(parts, "preload")
	}
	return strings.Join(parts, "; ")
}
