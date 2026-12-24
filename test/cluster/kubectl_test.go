package main

import (
	"errors"
	"os"
	"path/filepath"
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

// The directory still holds the archive and the checksums of the version before. A download whose checksums cannot
// be fetched must not replace the release folder with files that nothing checked.
func TestDownloadStopsWithoutTheChecksums(t *testing.T) {
	page, err := os.ReadFile("../../" + kubectlGuide)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(t.TempDir(), "run.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = log.Close() })
	e := &environment{repo: "../..", dir: t.TempDir(), log: log}
	r := &direct{s: &installation{e: e}, dir: filepath.Join(e.dir, "shelly"), page: string(page)}
	err = errors.Join(os.Mkdir(filepath.Join(e.dir, "packages"), 0o700), os.Mkdir(r.dir, 0o700), e.releases(t.Context()),
		r.get(t.Context(), previous), os.Remove(filepath.Join(e.dir, "packages", "download", next, "SHA256SUMS")))
	if err != nil {
		t.Fatal(err)
	}
	deployment := filepath.Join(r.dir, "release/base/deployment.yaml")
	before, err := os.ReadFile(deployment)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.get(t.Context(), next); err == nil {
		t.Error("the download without checksums did not fail")
	}
	after, err := os.ReadFile(deployment)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("the release folder was replaced by unchecked files")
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
	// A longer command is not the shorter one.
	if onPage("```sh\nkubectl apply -k mine/storage\n```\nAnd `kubectl apply -k mine/storage`.", applyMine) == nil {
		t.Errorf("%q counts as shown where only the command for mine/storage is", applyMine)
	}
}
