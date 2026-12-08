package main

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestTheDockerfileStampsTheBuildIntoTheBinaryAndRefusesAnEmptyOne(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("..", "..", "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	text := string(raw)

	if !regexp.MustCompile(`(?m)^ARG PROCESSOR_BUILD$`).MatchString(text) {
		t.Fatalf("the Dockerfile does not declare ARG PROCESSOR_BUILD")
	}
	if !regexp.MustCompile(`(?m)^RUN test -n "\$\{PROCESSOR_BUILD\}" \|\| .*PROCESSOR_BUILD is required.*exit 1`).MatchString(text) {
		t.Fatalf("the Dockerfile does not refuse an empty PROCESSOR_BUILD with a message naming the flag")
	}

	var goBuild string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "RUN ") && strings.Contains(line, "go build") {
			goBuild = line
		}
	}
	if goBuild == "" {
		t.Fatal("the Dockerfile has no RUN line with go build")
	}
	if !strings.Contains(goBuild, "-X main.build=${PROCESSOR_BUILD}") {
		t.Fatalf("the go build line does not stamp main.build from PROCESSOR_BUILD: %s", goBuild)
	}
}

func TestTheDockerfileStampsTheSymbolTheBinaryDeclares(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	if !regexp.MustCompile(`(?m)^var build string$`).Match(raw) {
		t.Fatal("main.go does not declare the package-level variable build the Dockerfile stamps")
	}
}

func TestTheImageBuildsOnlyTheProcessorCommandAndNeverReceivesTheFixtureServer(t *testing.T) {
	t.Parallel()

	dockerfile, err := os.ReadFile(filepath.Join("..", "..", "Dockerfile"))
	if err != nil {
		t.Fatalf("read Dockerfile: %v", err)
	}
	var builds []string
	for _, line := range strings.Split(string(dockerfile), "\n") {
		if strings.Contains(line, "go build") {
			builds = append(builds, line)
		}
	}
	if len(builds) != 1 || !strings.HasSuffix(builds[0], " ./cmd/processor") {
		t.Fatalf("the Dockerfile builds %q, want exactly one go build of ./cmd/processor", builds)
	}
	if strings.Contains(string(dockerfile), "uifixtures") {
		t.Fatal("the Dockerfile mentions the fixture server")
	}
	ignore, err := os.ReadFile(filepath.Join("..", "..", ".dockerignore"))
	if err != nil {
		t.Fatalf("read .dockerignore: %v", err)
	}
	if !slices.Contains(strings.Split(string(ignore), "\n"), "cmd/uifixtures") {
		t.Fatal(".dockerignore does not keep cmd/uifixtures out of the build context")
	}
	if _, err := os.Stat(filepath.Join("..", "uifixtures", "main.go")); err != nil {
		t.Fatalf("scenario broken: the fixture server is not where the ignore entry points: %v", err)
	}
}
