package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	ansiReset = "\x1b[0m"
	ansiBold  = "\x1b[1m"
	ansiDim   = "\x1b[2m"
	ansiWing  = "\x1b[38;2;255;87;51m"  // #FF5733 Coral-Orange upper wing
	ansiFold  = "\x1b[38;2;50;108;229m" // #326CE5 Kubernetes Blue structural fold
	ansiRight = "\x1b[38;2;245;158;11m" // #F59E0B Sunny Amber lower-right wing
	ansiFin   = "\x1b[38;2;16;185;129m" // #10B981 Mint-Teal tucked fin
)

// formatBanner builds the 5-line Paper Dart startup banner with the running
// operator version. When color is false (e.g. NO_COLOR or TERM=dumb), ANSI
// escape sequences are omitted so logs remain clean in plain-text collectors.
func formatBanner(ver string, color bool) string {
	displayVer := formatVersionLabel(ver)

	if !color {
		return "\n" +
			"              _./\n" +
			"        _..--' /\n" +
			"  .--' ••• .-'/   webapp-operator " + displayVer + "\n" +
			"   `-.  .-'  /    Kubernetes-native static web apps\n" +
			"      |/  `-/\n\n"
	}

	return "\n" +
		"              " + ansiWing + "_." + ansiRight + "/" + ansiReset + "\n" +
		"        " + ansiWing + "_..--'" + ansiReset + " " + ansiRight + "/" + ansiReset + "\n" +
		"  " + ansiWing + ".--'" + ansiReset + " " + ansiBold + "•••" + ansiReset + " " + ansiFold + ".-'" + ansiRight + "/" + ansiReset + "   " + ansiBold + "webapp-operator" + ansiReset + " " + ansiFold + displayVer + ansiReset + "\n" +
		"   " + ansiWing + "`-." + ansiReset + "  " + ansiFold + ".-'" + ansiReset + "  " + ansiRight + "/" + ansiReset + "    " + ansiDim + "Kubernetes-native static web apps" + ansiReset + "\n" +
		"      " + ansiFold + "|" + ansiFin + "/" + ansiReset + "  " + ansiRight + "`-/" + ansiReset + "\n\n"
}

// formatVersionLabel normalizes semantic version strings (e.g. "1.3.0" -> "v1.3.0")
// while leaving pre-prefixed ("v1.3.0") or non-semver tags ("dev") untouched.
func formatVersionLabel(ver string) string {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		return "dev"
	}
	if len(ver) > 0 && ver[0] >= '0' && ver[0] <= '9' {
		return "v" + ver
	}
	return ver
}

// useColorBanner returns true unless the environment explicitly opts out of
// ANSI color via NO_COLOR (https://no-color.org/) or TERM=dumb. We intentionally
// do not gate on isTTY so `kubectl logs` preserves the colored boot banner.
func useColorBanner() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	return true
}

// printBanner writes the operator startup banner to w. Errors are ignored
// because banner output is purely informational and must never block startup.
func printBanner(w io.Writer, ver string) {
	_, _ = fmt.Fprint(w, formatBanner(ver, useColorBanner()))
}
