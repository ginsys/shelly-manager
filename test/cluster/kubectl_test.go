package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The files of a release and the reader's folder, made as the cluster run makes them, without a cluster.
func TestKubectlRouteMakesTheReadersFolder(t *testing.T) {
	page, err := os.ReadFile("../../" + kubectlGuide)
	if err != nil {
		t.Fatal(err)
	}
	for _, pods := range []int{1, 2} {
		log, err := os.Create(filepath.Join(t.TempDir(), "run.log"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = log.Close() })
		e := &environment{repo: "../..", dir: t.TempDir(), log: log}
		r := &direct{
			s:   &installation{e: e, parameters: map[string]any{"replicas": pods}},
			dir: filepath.Join(e.dir, "shelly"), page: string(page),
		}
		if err = errors.Join(os.Mkdir(filepath.Join(e.dir, "packages"), 0o700), os.Mkdir(r.dir, 0o700)); err != nil {
			t.Fatal(err)
		}
		for _, step := range []func() error{
			func() error { return e.releases(t.Context()) },
			func() error { return r.get(t.Context(), next) },
			r.folder,
		} {
			if err = step(); err != nil {
				t.Fatalf("%d pod(s): %v", pods, err)
			}
		}
		for _, file := range []string{"release/base/deployment.yaml", "release/restore-job.yaml", "mine/kustomization.yaml"} {
			if _, err = os.Stat(filepath.Join(r.dir, file)); err != nil {
				t.Error(err)
			}
		}
		settings, err := os.ReadFile(filepath.Join(r.dir, "mine/shelly-manager.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(settings), scanRange) || strings.Contains(string(settings), "192.168.") {
			t.Errorf("%d pod(s): the server would not scan only %s:\n%s", pods, scanRange, settings)
		}
	}
}

// The cluster run types these; a page that no longer shows one fails here, without a cluster.
func TestGuideShowsTheCommandsOfTheKubectlRoute(t *testing.T) {
	content, err := os.ReadFile("../../" + kubectlGuide)
	if err != nil {
		t.Fatal(err)
	}
	page := string(content)
	for _, line := range guideCommands {
		if err = onPage(page, line); err != nil {
			t.Error(err)
		}
	}
	files, script, err := downloadSteps(page, "v1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"shelly-manager-kubernetes-v1.2.3.tar.gz", "SHA256SUMS"}; !slices.Equal(files, want) {
		t.Errorf("the page downloads %v, not %v", files, want)
	}
	for _, part := range []string{"sha256sum --ignore-missing -c SHA256SUMS", "tar -xzf shelly-manager-kubernetes-v1.2.3.tar.gz -C release"} {
		if !strings.Contains(script, part) {
			t.Errorf("the download commands lack %q:\n%s", part, script)
		}
	}
}
