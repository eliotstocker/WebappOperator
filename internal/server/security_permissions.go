package server

import (
	"fmt"
	"sort"
	"strings"

	webappv1alpha1 "github.com/eliotstocker/webapp-operator/api/v1alpha1"
)

func mergePermissionsPolicy(perms map[string][]string, spec *webappv1alpha1.PermissionsPolicySpec) {
	features := []struct {
		name string
		vals []string
	}{
		{"camera", spec.Camera},
		{"microphone", spec.Microphone},
		{"geolocation", spec.Geolocation},
		{"payment", spec.Payment},
		{"usb", spec.USB},
		{"fullscreen", spec.Fullscreen},
		{"display-capture", spec.DisplayCapture},
	}
	for _, f := range features {
		if f.vals != nil {
			perms[f.name] = f.vals
		}
	}
	for k, v := range spec.Extra {
		if v == nil {
			perms[k] = []string{}
		} else {
			perms[k] = v
		}
	}
}

func formatPermissionsPolicy(perms map[string][]string) string {
	keys := make([]string, 0, len(perms))
	for k := range perms {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, formatPermissionsFeature(k, perms[k]))
	}
	return strings.Join(parts, ", ")
}

func formatPermissionsFeature(name string, origins []string) string {
	if len(origins) == 0 || (len(origins) == 1 && origins[0] == "none") {
		return name + "=()"
	}
	if len(origins) == 1 && origins[0] == "*" {
		return name + "=*"
	}
	formatted := make([]string, 0, len(origins))
	for _, o := range origins {
		if o == "self" || o == "*" || o == "src" {
			formatted = append(formatted, o)
		} else {
			formatted = append(formatted, `"`+o+`"`)
		}
	}
	return fmt.Sprintf("%s=(%s)", name, strings.Join(formatted, " "))
}
