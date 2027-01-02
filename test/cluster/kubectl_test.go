package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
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

// The directory still holds the archive and the checksums of the version before. A download that cannot be checked,
// or whose check fails, must not replace the release folder; nor does a download command that writes no file.
func TestDownloadStopsWithoutAGoodDownload(t *testing.T) {
	page, err := os.ReadFile("../../" + kubectlGuide)
	if err != nil {
		t.Fatal(err)
	}
	for name, spoil := range map[string]func(r *direct, assets string) error{
		"no checksums": func(_ *direct, assets string) error { return os.Remove(filepath.Join(assets, "SHA256SUMS")) },
		"wrong checksum": func(_ *direct, assets string) error {
			line := strings.Repeat("0", 64) + "  shelly-manager-kubernetes-" + next + ".tar.gz\n"
			return os.WriteFile(filepath.Join(assets, "SHA256SUMS"), []byte(line), 0o600)
		},
		"curl without -O": func(r *direct, _ string) error {
			r.page = strings.Replace(r.page, "curl -fLO", "curl -fL", 1)
			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			log, err := os.Create(filepath.Join(t.TempDir(), "run.log"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = log.Close() })
			e := &environment{repo: "../..", dir: t.TempDir(), log: log}
			r := &direct{s: &installation{e: e}, dir: filepath.Join(e.dir, "shelly"), page: string(page)}
			err = errors.Join(os.Mkdir(filepath.Join(e.dir, "packages"), 0o700), os.Mkdir(r.dir, 0o700), e.releases(t.Context()),
				r.get(t.Context(), previous), spoil(r, filepath.Join(e.dir, "packages", "download", next)))
			if err != nil {
				t.Fatal(err)
			}
			deployment := filepath.Join(r.dir, "release/base/deployment.yaml")
			before, err := os.ReadFile(deployment)
			if err != nil {
				t.Fatal(err)
			}
			if err = r.get(t.Context(), next); err == nil {
				t.Error("the download did not fail")
			}
			after, err := os.ReadFile(deployment)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Error("the release folder was replaced")
			}
		})
	}
}

// A reader follows one section, not the page: each shows its own commands, in this order, in its shell blocks and
// in its text. The "&&" that stops a block at a failed command counts.
func TestGuideSectionsShowTheirCommands(t *testing.T) {
	page, err := os.ReadFile("../../" + kubectlGuide)
	if err != nil {
		t.Fatal(err)
	}
	const and = " &&"
	for heading, want := range map[string]struct{ blocks, inline []string }{
		"Install": {blocks: []string{applyStorage + and, applyMine + and, rolloutStatus, forwardPort}},
		"Change a setting": {
			blocks: []string{applyMine + and, rolloutStatus},
			inline: []string{serverLog, restartServer, applyMine},
		},
		"Upgrade": {blocks: []string{applyMine + and, rolloutStatus, allLogs}, inline: []string{applyMine, restartServer}},
		"Go back": {
			blocks: []string{listServers, podLog, stopServer + and, listServers},
			inline: []string{applyMine, listEvents, applyMine},
		},
		"Restore": {inline: []string{applyMine}},
		"Remove":  {blocks: []string{removeMine}, inline: []string{applyMine, removeStorage, "kubectl apply -k"}},
	} {
		section := regexp.MustCompile(`(?s)\n## ` + heading + `\n(.*?)\n## `).FindStringSubmatch(string(page))
		if section == nil {
			t.Errorf("the page has no section %q", heading)
			continue
		}
		var blocks, inline []string
		for _, block := range shellBlock.FindAllStringSubmatch(section[1], -1) {
			for _, line := range strings.Split(strings.TrimSpace(block[1]), "\n") {
				blocks = append(blocks, strings.TrimSpace(line))
			}
		}
		for _, span := range inlineCode.FindAllStringSubmatch(codeBlock.ReplaceAllString(section[1], ""), -1) {
			if command := strings.Join(strings.Fields(span[1]), " "); strings.HasPrefix(command, "kubectl ") {
				inline = append(inline, command)
			}
		}
		if !slices.Equal(blocks, want.blocks) || !slices.Equal(inline, want.inline) {
			t.Errorf("%q shows the commands %q and %q, not %q and %q", heading, blocks, inline, want.blocks, want.inline)
		}
	}
}

// The cluster run goes back with this command in the Job; the page a person follows shows the same one.
func TestGoBackPageShowsTheJobTheClusterRunUses(t *testing.T) {
	page, err := os.ReadFile("../../docs/guides/kubernetes-upgrade-and-recovery.md")
	if err != nil {
		t.Fatal(err)
	}
	// The section a person follows, not anywhere on the page.
	_, section, _ := strings.Cut(string(page), "\n### Go back with SQLite\n")
	section, _, _ = strings.Cut(section, "\n## ")
	want := strings.TrimSuffix(asideCommand("BACKUP-FILE-NAME", "/data/upgraded"), "\n          env:")
	if !strings.Contains(section, "```yaml\n          "+want+"\n```") {
		t.Errorf("the section does not show the command the cluster run uses:\n%s", want)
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
