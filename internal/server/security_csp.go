package server

import (
	"sort"
	"strings"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
)

func defaultStrictCSPDirectives() *webappv1alpha1.CSPDirectives {
	return &webappv1alpha1.CSPDirectives{
		DefaultSrc:     []string{"'self'"},
		ScriptSrc:      []string{"'self'"},
		StyleSrc:       []string{"'self'", "'unsafe-inline'"},
		ImgSrc:         []string{"'self'", "data:", "https:"},
		ObjectSrc:      []string{"'none'"},
		BaseURI:        []string{"'self'"},
		FrameAncestors: []string{"'none'"},
	}
}

func formatCSPDirectives(d *webappv1alpha1.CSPDirectives) string {
	type dirEntry struct {
		name string
		vals []string
	}
	ordered := []dirEntry{
		{"default-src", d.DefaultSrc},
		{"script-src", d.ScriptSrc},
		{"style-src", d.StyleSrc},
		{"img-src", d.ImgSrc},
		{"connect-src", d.ConnectSrc},
		{"font-src", d.FontSrc},
		{"object-src", d.ObjectSrc},
		{"media-src", d.MediaSrc},
		{"frame-src", d.FrameSrc},
		{"frame-ancestors", d.FrameAncestors},
		{"base-uri", d.BaseURI},
		{"form-action", d.FormAction},
	}

	var parts []string
	for _, e := range ordered {
		if len(e.vals) > 0 {
			parts = append(parts, e.name+" "+strings.Join(e.vals, " "))
		}
	}

	if len(d.Extra) > 0 {
		extraKeys := make([]string, 0, len(d.Extra))
		for k := range d.Extra {
			extraKeys = append(extraKeys, k)
		}
		sort.Strings(extraKeys)
		for _, k := range extraKeys {
			if len(d.Extra[k]) > 0 {
				parts = append(parts, k+" "+strings.Join(d.Extra[k], " "))
			}
		}
	}

	if d.UpgradeInsecureRequests {
		parts = append(parts, "upgrade-insecure-requests")
	}
	if d.ReportURI != "" {
		parts = append(parts, "report-uri "+d.ReportURI)
	}
	return strings.Join(parts, "; ")
}

func appendCSPScriptHash(csp, hash string) string {
	directives := strings.Split(csp, ";")
	for i, rawDir := range directives {
		dir := strings.TrimSpace(rawDir)
		if strings.HasPrefix(dir, "script-src ") || dir == "script-src" {
			if strings.Contains(dir, "'unsafe-inline'") || strings.Contains(dir, hash) {
				return csp
			}
			directives[i] = dir + " " + hash
			for j := range directives {
				if j != i {
					directives[j] = strings.TrimSpace(directives[j])
				}
			}
			return strings.Join(directives, "; ")
		}
	}
	return csp
}
