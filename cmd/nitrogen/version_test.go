package main

import (
	"regexp"
	"runtime/debug"
	"strings"
	"testing"
)

func TestModuleVersion(t *testing.T) {
	stamped := func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "v2.4.1"}}, true
	}
	if got := moduleVersion(stamped); got != "2.4.1" {
		t.Fatalf("stamped = %q", got)
	}
	devel := func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, true
	}
	if got := moduleVersion(devel); got != devVersion {
		t.Fatalf("devel = %q", got)
	}
}

// The templates carry the Go version as text; an image older than the go line
// of the project does not build it.
func TestTemplatesUseMinGo(t *testing.T) {
	entries, err := projectTemplateFS.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	image := regexp.MustCompile(`golang:(\S+)`)
	images := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := projectTemplateFS.ReadFile("templates/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range image.FindAllStringSubmatch(string(b), -1) {
			images++
			if m[1] != minGoMinor+"-alpine" {
				t.Errorf("%s: golang:%s, want %s-alpine", e.Name(), m[1], minGoMinor)
			}
		}
		if e.Name() == "go.mod.tmpl" && !strings.Contains(string(b), "\ngo "+minGo+"\n") {
			t.Errorf("go.mod.tmpl: want go %s", minGo)
		}
	}
	if images == 0 {
		t.Error("no Dockerfile template found")
	}
}
