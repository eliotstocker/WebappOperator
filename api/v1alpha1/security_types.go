package v1alpha1

// SecurityPreset defines a baseline set of HTTP security headers for web applications.
// +kubebuilder:validation:Enum=none;standard;strict
type SecurityPreset string

const (
	SecurityPresetNone     SecurityPreset = "none"
	SecurityPresetStandard SecurityPreset = "standard"
	SecurityPresetStrict   SecurityPreset = "strict"
)

// HSTSSpec configures the Strict-Transport-Security header.
type HSTSSpec struct {
	// Enabled controls whether the Strict-Transport-Security header is emitted.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// MaxAge sets the max-age directive in seconds. Defaults to 31536000 (1 year).
	// +kubebuilder:default=31536000
	// +optional
	MaxAge *int32 `json:"maxAge,omitempty"`

	// IncludeSubDomains appends the includeSubDomains directive.
	// +optional
	IncludeSubDomains bool `json:"includeSubDomains,omitempty"`

	// Preload appends the preload directive. Only enable once all subdomains support HTTPS.
	// +optional
	Preload bool `json:"preload,omitempty"`
}

// PermissionsPolicySpec configures browser feature permissions as structured directives.
// Each slice accepts origins ("self", "*", "https://example.com") or an empty slice [] / ["none"] to disable.
type PermissionsPolicySpec struct {
	// Camera controls access to camera devices.
	// +optional
	Camera []string `json:"camera,omitempty"`

	// Microphone controls access to microphone devices.
	// +optional
	Microphone []string `json:"microphone,omitempty"`

	// Geolocation controls access to the Geolocation API.
	// +optional
	Geolocation []string `json:"geolocation,omitempty"`

	// Payment controls access to the Payment Request API.
	// +optional
	Payment []string `json:"payment,omitempty"`

	// USB controls access to the WebUSB API.
	// +optional
	USB []string `json:"usb,omitempty"`

	// Fullscreen controls access to requestFullscreen().
	// +optional
	Fullscreen []string `json:"fullscreen,omitempty"`

	// DisplayCapture controls access to getDisplayMedia().
	// +optional
	DisplayCapture []string `json:"displayCapture,omitempty"`

	// Extra allows configuring additional Permissions-Policy feature directives by name.
	// +optional
	Extra map[string][]string `json:"extra,omitempty"`
}

// CSPDirectives defines structured Content-Security-Policy directives.
type CSPDirectives struct {
	// DefaultSrc sets the default-src fallback directive.
	// +optional
	DefaultSrc []string `json:"defaultSrc,omitempty"`

	// ScriptSrc sets the script-src directive.
	// +optional
	ScriptSrc []string `json:"scriptSrc,omitempty"`

	// StyleSrc sets the style-src directive.
	// +optional
	StyleSrc []string `json:"styleSrc,omitempty"`

	// ImgSrc sets the img-src directive.
	// +optional
	ImgSrc []string `json:"imgSrc,omitempty"`

	// ConnectSrc sets the connect-src directive.
	// +optional
	ConnectSrc []string `json:"connectSrc,omitempty"`

	// FontSrc sets the font-src directive.
	// +optional
	FontSrc []string `json:"fontSrc,omitempty"`

	// ObjectSrc sets the object-src directive.
	// +optional
	ObjectSrc []string `json:"objectSrc,omitempty"`

	// MediaSrc sets the media-src directive.
	// +optional
	MediaSrc []string `json:"mediaSrc,omitempty"`

	// FrameSrc sets the frame-src directive.
	// +optional
	FrameSrc []string `json:"frameSrc,omitempty"`

	// FrameAncestors sets the frame-ancestors directive.
	// +optional
	FrameAncestors []string `json:"frameAncestors,omitempty"`

	// BaseURI sets the base-uri directive.
	// +optional
	BaseURI []string `json:"baseUri,omitempty"`

	// FormAction sets the form-action directive.
	// +optional
	FormAction []string `json:"formAction,omitempty"`

	// UpgradeInsecureRequests appends the upgrade-insecure-requests directive.
	// +optional
	UpgradeInsecureRequests bool `json:"upgradeInsecureRequests,omitempty"`

	// ReportURI sets the report-uri directive for CSP violation reports.
	// +optional
	ReportURI string `json:"reportUri,omitempty"`

	// Extra allows specifying additional CSP directives by kebab-case directive name.
	// +optional
	Extra map[string][]string `json:"extra,omitempty"`
}

// CSPSpec configures Content-Security-Policy emission.
type CSPSpec struct {
	// Enabled controls whether Content-Security-Policy is emitted.
	// Defaults to true when Directives or Raw is set, or under the "strict" preset.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// ReportOnly emits Content-Security-Policy-Report-Only instead of enforcing.
	// +optional
	ReportOnly bool `json:"reportOnly,omitempty"`

	// Raw specifies a literal Content-Security-Policy header value, overriding Directives.
	// +optional
	Raw string `json:"raw,omitempty"`

	// Directives configures structured Content-Security-Policy directives.
	// +optional
	Directives *CSPDirectives `json:"directives,omitempty"`
}

// SecuritySpec defines HTTP security headers applied to responses for this website.
type SecuritySpec struct {
	// Preset selects a baseline header profile ("none", "standard", "strict").
	// +optional
	Preset SecurityPreset `json:"preset,omitempty"`

	// ContentTypeOptions emits "X-Content-Type-Options: nosniff" when true.
	// +optional
	ContentTypeOptions *bool `json:"contentTypeOptions,omitempty"`

	// FrameOptions sets X-Frame-Options ("DENY", "SAMEORIGIN", or "disabled").
	// +kubebuilder:validation:Enum=DENY;SAMEORIGIN;disabled
	// +optional
	FrameOptions string `json:"frameOptions,omitempty"`

	// ReferrerPolicy sets the Referrer-Policy header (or "disabled").
	// +optional
	ReferrerPolicy string `json:"referrerPolicy,omitempty"`

	// COOP sets Cross-Origin-Opener-Policy ("same-origin", "same-origin-allow-popups", "unsafe-none", or "disabled").
	// +kubebuilder:validation:Enum=same-origin;same-origin-allow-popups;unsafe-none;disabled
	// +optional
	COOP string `json:"coop,omitempty"`

	// CORP sets Cross-Origin-Resource-Policy ("same-origin", "same-site", "cross-origin", or "disabled").
	// +kubebuilder:validation:Enum=same-origin;same-site;cross-origin;disabled
	// +optional
	CORP string `json:"corp,omitempty"`

	// COEP sets Cross-Origin-Embedder-Policy ("unsafe-none", "credentialless", "require-corp", or "disabled").
	// +kubebuilder:validation:Enum=unsafe-none;credentialless;require-corp;disabled
	// +optional
	COEP string `json:"coep,omitempty"`

	// XSSProtection emits "X-XSS-Protection: 0" when true to disable legacy buggy XSS auditors.
	// +optional
	XSSProtection *bool `json:"xssProtection,omitempty"`

	// HSTS configures Strict-Transport-Security.
	// +optional
	HSTS *HSTSSpec `json:"hsts,omitempty"`

	// PermissionsPolicy configures the Permissions-Policy header using structured feature keys.
	// +optional
	PermissionsPolicy *PermissionsPolicySpec `json:"permissionsPolicy,omitempty"`

	// CSP configures Content-Security-Policy.
	// +optional
	CSP *CSPSpec `json:"csp,omitempty"`

	// CustomHeaders sets or overrides arbitrary response headers.
	// +optional
	CustomHeaders map[string]string `json:"customHeaders,omitempty"`
}
