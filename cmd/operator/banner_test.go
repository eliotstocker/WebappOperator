package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestFormatBanner(t *testing.T) {
	colored := formatBanner("1.3.0", true)
	if !strings.Contains(colored, "\x1b[38;2;50;108;229m") {
		t.Error("expected Kubernetes Blue ANSI sequence in colored banner")
	}
	if !strings.Contains(colored, "webapp-operator") || !strings.Contains(colored, "v1.3.0") {
		t.Errorf("expected name and version in colored banner, got:\n%s", colored)
	}

	plain := formatBanner("1.3.0", false)
	if strings.Contains(plain, "\x1b[") {
		t.Errorf("expected no ANSI sequences in plain banner, got:\n%q", plain)
	}
	if !strings.Contains(plain, "webapp-operator v1.3.0") {
		t.Errorf("expected version label in plain banner, got:\n%s", plain)
	}
}

func TestFormatVersionLabel(t *testing.T) {
	cases := map[string]string{
		"1.3.0":  "v1.3.0",
		"v1.3.0": "v1.3.0",
		"dev":    "dev",
		"":       "dev",
	}
	for in, want := range cases {
		if got := formatVersionLabel(in); got != want {
			t.Errorf("formatVersionLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrintBannerRespectsNoColor(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var buf bytes.Buffer
	printBanner(&buf, "1.3.0")
	if strings.Contains(buf.String(), "\x1b[") {
		t.Errorf("expected NO_COLOR=1 to disable ANSI codes, got:\n%q", buf.String())
	}
	if !strings.Contains(buf.String(), "v1.3.0") {
		t.Errorf("expected version in printed banner, got:\n%s", buf.String())
	}
}
