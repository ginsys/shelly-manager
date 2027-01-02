package main

// This file is "--route kubectl": it follows docs/guides/kubernetes-without-flux.md on a cluster without Flux.
// The folder a reader writes comes from the YAML blocks of that page, the download commands come from its first
// shell block, and every kubectl command it types has to be on the page.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ginsys/shelly-manager/internal/deploytest"
)

const kubectlGuide = "docs/guides/kubernetes-without-flux.md"

// The commands of the page.
const (
	applyStorage  = "kubectl apply -k mine/storage"
	applyMine     = "kubectl apply -k mine"
	rolloutStatus = "kubectl -n shelly-manager rollout status deployment/shelly-manager"
	restartServer = "kubectl -n shelly-manager rollout restart deployment/shelly-manager"
	serverLog     = "kubectl -n shelly-manager logs deployment/shelly-manager"
	stopServer    = "kubectl -n shelly-manager scale deployment/shelly-manager --replicas=0"
	listServers   = "kubectl -n shelly-manager get pods -l app.kubernetes.io/name=shelly-manager"
	removeMine    = "kubectl delete -k mine"
	removeStorage = "kubectl delete -k mine/storage"
	// Shown to the reader; the run has no pod to name, no rollout that stays stuck, reads each pod's log by itself
	// and forwards a port of its own.
	allLogs     = "kubectl -n shelly-manager logs -l app.kubernetes.io/name=shelly-manager --tail=-1 --prefix"
	podLog      = "kubectl -n shelly-manager logs <pod>"
	listEvents  = "kubectl -n shelly-manager get events"
	forwardPort = "kubectl -n shelly-manager port-forward service/shelly-manager 8080"
)

var guideCommands = []string{
	applyStorage, applyMine, rolloutStatus, restartServer, serverLog, stopServer, listServers, removeMine, removeStorage,
}

var (
	releaseSection = regexp.MustCompile(`(?s)## Get the files of a release\n(.*?)\n## `)
	shellBlock     = regexp.MustCompile("(?s)```sh\n(.*?)```")
	codeBlock      = regexp.MustCompile("(?s)```.*?```")
	inlineCode     = regexp.MustCompile("`([^`]+)`")
)

// makeFolder is the first block of the page, which the reader runs once.
const makeFolder = "mkdir -p shelly && cd shelly"

// checkRoute refuses a choice of --route and --db that this command cannot run.
func checkRoute(o options) error {
	switch {
	case o.route == "flux":
		return nil
	case o.route != "kubectl":
		return errors.New("--route: flux or kubectl")
	case o.database != "sqlite" && o.database != "postgres":
		return errors.New("--route kubectl: --db sqlite or postgres")
	}
	return nil
}

// direct is an installation as the page without Flux makes it.
type direct struct {
	s    *installation
	dir  string // the reader's "shelly" folder
	page string
}

// onPage reports an error unless the page shows exactly this command: as a line of a shell block, without the
// "&&" that joins it to the next, or as inline code, whose lines the page may wrap.
func onPage(page, line string) error {
	for _, block := range shellBlock.FindAllStringSubmatch(page, -1) {
		for _, shown := range strings.Split(block[1], "\n") {
			if strings.TrimSuffix(strings.TrimSpace(shown), " &&") == line {
				return nil
			}
		}
	}
	for _, span := range inlineCode.FindAllStringSubmatch(codeBlock.ReplaceAllString(page, ""), -1) {
		if strings.Join(strings.Fields(span[1]), " ") == line {
			return nil
		}
	}
	return fmt.Errorf("the page does not show %q", line)
}

// typed runs a command of the page in the reader's folder.
func (r *direct) typed(ctx context.Context, line string, more ...string) (string, error) {
	if err := onPage(r.page, line); err != nil {
		return "", err
	}
	args := append(strings.Fields(strings.TrimPrefix(line, "kubectl ")), more...)
	return r.s.k.kubectl(ctx, command{args: args, dir: r.dir})
}

func (r *direct) apply(ctx context.Context) error {
	_, err := r.typed(ctx, applyMine)
	return err
}

// replace changes one text of one of the reader's files, as the reader does in an editor.
func (r *direct) replace(file, old, replacement string) error {
	return replaceOnce(filepath.Join(r.dir, "mine", file), old, replacement)
}

// running waits as the page does, and then until only pods of the version of s.tag are left.
func (r *direct) running(ctx context.Context) error {
	s := r.s
	// The page gives no time limit; a test must end.
	if _, err := r.typed(ctx, rolloutStatus, "--timeout=10m"); err != nil {
		return err
	}
	return waitFor(ctx, 8*time.Minute, "the server of "+s.tag+" runs", func(ctx context.Context) error {
		got, err := s.k.server(ctx)
		if err != nil {
			return err
		}
		if want := serverImage(inCluster, s.tag); got.image != want {
			return fmt.Errorf("the Deployment names %s, not %s", got.image, want)
		}
		list, err := s.k.pods(ctx)
		if err == nil && len(list) != s.replicas() {
			err = fmt.Errorf("%d pods, not %d", len(list), s.replicas())
		}
		return err
	})
}

// releases makes what a release attaches for this route: the package in one archive, and SHA256SUMS.
func (e *environment) releases(ctx context.Context) error {
	for _, version := range []string{previous, next} {
		dir := filepath.Join(e.dir, "packages", version)
		assets := filepath.Join(e.dir, "packages", "download", version)
		if err := os.MkdirAll(assets, 0o700); err != nil {
			return err
		}
		if _, err := e.execute(ctx, command{name: "scripts/release/package-kubernetes.sh", env: []string{"PACKAGE_STAND_IN=1"},
			args: []string{"deploy/kubernetes", dir, version, serverImage(inCluster, version), inCluster + "/shelly-provisioner:not-built"}}); err != nil {
			return err
		}
		archive := "shelly-manager-kubernetes-" + version + ".tar.gz"
		if _, err := e.execute(ctx, command{name: "tar", args: []string{"-C", dir, "-czf", filepath.Join(assets, archive), "."}}); err != nil {
			return err
		}
		sums, err := e.execute(ctx, command{name: "sha256sum", args: []string{archive}, dir: assets})
		if err != nil {
			return err
		}
		// A release lists more files than the page downloads, so the page's check must take its own line only.
		sums += strings.Repeat("0", 64) + "  a-file-the-page-does-not-download.tar.gz\n"
		if err = os.WriteFile(filepath.Join(assets, "SHA256SUMS"), []byte(sums), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// downloadScript is the page's download commands, run as they are. No release holds this version, so curl is a
// function that takes the file from assets, and only for an address of that release.
func downloadScript(page, version, assets string) (string, error) {
	section := releaseSection.FindStringSubmatch(page)
	if section == nil {
		return "", errors.New("the page has no download commands")
	}
	blocks := shellBlock.FindAllStringSubmatch(section[1], -1)
	if len(blocks) != 2 || strings.TrimSpace(blocks[0][1]) != makeFolder {
		return "", fmt.Errorf("the page does not show %q and then one download block", makeFolder)
	}
	base := "https://github.com/ginsys/shelly-manager/releases/download/" + version + "/"
	curl := `curl() {
  case "$*" in
    "-fLO ` + base + `shelly-manager-kubernetes-` + version + `.tar.gz" | "-fLO ` + base + `SHA256SUMS")
      cp '` + assets + `'/"${2##*/}" . ;;
    *) echo "no file of this release: $*" >&2; return 22 ;;
  esac
}
`
	return curl + strings.ReplaceAll(blocks[1][1], "vX.Y.Z", version), nil
}

// get is "Get the files of a release".
func (r *direct) get(ctx context.Context, version string) error {
	assets, err := filepath.Abs(filepath.Join(r.s.e.dir, "packages", "download", version))
	if err != nil {
		return err
	}
	script, err := downloadScript(r.page, version, assets)
	if err != nil {
		return err
	}
	_, err = r.s.e.execute(ctx, command{name: "sh", args: []string{"-c", script}, dir: r.dir})
	return err
}

// folder writes mine as the page shows it, with the network and the database host of this run.
func (r *direct) folder() error {
	ids := []string{"sqlite", "settings"}
	if r.s.replicas() > 1 {
		ids = []string{"settings", "database", "postgresql", "database-ca"}
	}
	if err := deploytest.PageFolder([]byte(r.page), r.dir, ids...); err != nil {
		return err
	}
	// The server under test scans this range and nothing else.
	if err := r.replace("shelly-manager.yaml", "192.168.1.0/24", scanRange); err != nil {
		return err
	}
	if r.s.replicas() > 1 {
		return r.replace("shelly-manager.yaml", "pg.example.org", postgresHost)
	}
	return nil
}

// pageSecrets gives the database's Secrets the names and keys of the page's table; prepare made them under the
// names that the parameters of the Flux route use.
func (r *direct) pageSecrets(ctx context.Context) error {
	s := r.s
	stored, err := s.k.ns(ctx, "get", "secret", "database-password", "--output", "jsonpath={.data.password}")
	if err != nil {
		return err
	}
	password, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return errors.New("the database password read back is not base64")
	}
	return errors.Join(
		s.secret(ctx, namespace, "shelly-manager-database", map[string][]byte{"password": password}),
		s.secret(ctx, namespace, "shelly-manager-database-ca", map[string][]byte{"ca.crt": s.e.ca.pem}),
	)
}

func (r *direct) install(ctx context.Context) (string, error) {
	s := r.s
	s.k, s.tag = s.e.kube, previous
	var err error
	if s.key, err = newKey(); err != nil {
		return "", err
	}
	// "Steps 1 and 3 of the Flux route": the namespace and the Secrets of the two keys.
	if _, err = s.k.ctl(ctx, "create", "namespace", namespace); err != nil {
		return "", err
	}
	if _, err = s.createSecret(ctx); err != nil {
		return "", err
	}
	// An old key that is there but empty is none, as one that is missing: the other route has no entry.
	if err = s.createEncryptionSecret(ctx, "--from-literal=encryption-key-old="); err != nil {
		return "", err
	}
	if err = s.db.prepare(ctx); err != nil {
		return "", err
	}
	if s.replicas() > 1 {
		if err = r.pageSecrets(ctx); err != nil {
			return "", err
		}
	}
	if err = os.MkdirAll(r.dir, 0o700); err != nil {
		return "", err
	}
	if err = r.get(ctx, s.tag); err != nil {
		return "", err
	}
	if err = r.folder(); err != nil {
		return "", err
	}
	if s.replicas() == 1 {
		if _, err = r.typed(ctx, applyStorage); err != nil {
			return "", err
		}
	}
	if err = r.apply(ctx); err != nil {
		return "", err
	}
	if err = r.running(ctx); err != nil {
		return "", err
	}
	// The page's address, through its port forward: the web page, and the list of devices it asks for.
	content, err := s.status(ctx, http.MethodGet, "/", "", nil, http.StatusOK)
	if err != nil {
		return "", err
	}
	if !strings.Contains(strings.ToLower(string(content)), "<!doctype html") {
		return "", fmt.Errorf("the address does not give the web page: %.200s", content)
	}
	for _, at := range []string{"/readyz", "/api/v1/devices"} {
		if _, err = s.status(ctx, http.MethodGet, at, s.key, nil, http.StatusOK); err != nil {
			return "", err
		}
	}
	if err = s.record(ctx, installed); err != nil {
		return "", err
	}
	note := fmt.Sprintf("previous version, %d pod(s), web page and device list answer", s.replicas())
	return note, s.records(ctx, []string{installed}, nil)
}

func (r *direct) changeSetting(ctx context.Context) (string, error) {
	s := r.s
	before, err := s.k.server(ctx)
	if err != nil {
		return "", err
	}
	pods, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	if err = r.replace("shelly-manager.yaml", "level: info", "level: debug"); err != nil {
		return "", err
	}
	if err = r.apply(ctx); err != nil {
		return "", err
	}
	if err = r.running(ctx); err != nil {
		return "", err
	}
	got, err := s.k.server(ctx)
	if err != nil {
		return "", err
	}
	now, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	if got.settings == before.settings || now == pods {
		return "", fmt.Errorf("the pods or their settings file did not change: %s", got.settings)
	}
	return "pods replaced, the file they mount has the new value", s.mountedLevel(ctx, "debug")
}

func (r *direct) changedSecret(ctx context.Context) (string, error) {
	s := r.s
	old := s.key
	var err error
	if s.key, err = newKey(); err != nil {
		return "", err
	}
	if err = s.changeSecret(ctx); err != nil {
		return "", err
	}
	if _, err = r.typed(ctx, restartServer); err != nil {
		return "", err
	}
	if err = r.running(ctx); err != nil {
		return "", err
	}
	if _, err = s.status(ctx, http.MethodGet, guarded, old, nil, http.StatusUnauthorized); err != nil {
		return "", err
	}
	_, err = s.status(ctx, http.MethodGet, guarded, s.key, nil, http.StatusOK)
	return "old key 401, new key 200", err
}

func (r *direct) stop(ctx context.Context) error {
	if _, err := r.typed(ctx, stopServer); err != nil {
		return err
	}
	return waitFor(ctx, 8*time.Minute, "no server pod is left", func(ctx context.Context) error {
		left, err := r.typed(ctx, listServers, "--output", "name")
		if err == nil && strings.TrimSpace(left) != "" {
			err = fmt.Errorf("still there: %s", left)
		}
		return err
	})
}

func (r *direct) stopAndStart(ctx context.Context) (string, error) {
	if err := r.stop(ctx); err != nil {
		return "", err
	}
	if err := r.apply(ctx); err != nil {
		return "", err
	}
	if err := r.running(ctx); err != nil {
		return "", err
	}
	return "no pod while stopped, apply -k mine started the server again", r.s.records(ctx, []string{installed}, nil)
}

// newVersion is steps 1 and 2 of "Upgrade".
func (r *direct) newVersion(ctx context.Context) (string, error) {
	s := r.s
	s.tag = next
	if err := r.get(ctx, s.tag); err != nil {
		return "", err
	}
	if err := r.apply(ctx); err != nil {
		return "", err
	}
	if err := r.running(ctx); err != nil {
		return "", err
	}
	pods, err := s.serverPods(ctx)
	if err != nil {
		return "", err
	}
	finished, sealed := false, false
	for _, p := range pods {
		log, err := s.k.ns(ctx, "logs", p.Metadata.Name)
		if err != nil {
			return "", err
		}
		finished = finished || finishedStep4(log)
		sealed = sealed || strings.Contains(log, encrypted)
	}
	if !finished || !sealed {
		return "", fmt.Errorf("the new pods did not both finish step 4 (%t) and encrypt what is stored (%t)", finished, sealed)
	}
	return fmt.Sprintf("%d new pod(s), step 4 done, passwords encrypted", len(pods)), s.records(ctx, []string{installed}, nil)
}

func (r *direct) upgrade(ctx context.Context) (string, error) {
	if err := r.s.backup(ctx); err != nil {
		return "", err
	}
	if err := r.stopSeveral(ctx); err != nil {
		return "", err
	}
	return r.newVersion(ctx)
}

// stopSeveral is what the guide says for the first start with a key: no older server runs beside the new one.
// One pod is replaced without it.
func (r *direct) stopSeveral(ctx context.Context) error {
	if r.s.replicas() == 1 {
		return nil
	}
	return r.stop(ctx)
}

// olderFiles is "Go back": stop, restore the backup from before the upgrade, then the older files. Then the newer
// files again, for the proofs that follow.
func (r *direct) olderFiles(ctx context.Context) (string, error) {
	if err := r.stop(ctx); err != nil {
		return "", err
	}
	how, err := r.restore(ctx)
	if err != nil {
		return "", err
	}
	for _, version := range []string{previous, next} {
		r.s.tag = version
		if err := r.get(ctx, version); err != nil {
			return "", err
		}
		if version == next {
			if err := r.stopSeveral(ctx); err != nil {
				return "", err
			}
		}
		if err := r.apply(ctx); err != nil {
			return "", err
		}
		if err := r.running(ctx); err != nil {
			return "", err
		}
		if err := r.s.records(ctx, []string{installed, r.s.dumped}, nil); err != nil {
			return "", err
		}
	}
	return how + ", the older server ran, then the newer files again", nil
}

// wrongSetting is the warning under "Change a setting": no server, and the page's log command says why.
func (r *direct) wrongSetting(ctx context.Context) (string, error) {
	const good, bad = "agent_enrolment: strict}", "agent_enrolment: strikt}"
	const reason = `security.agent_enrolment must be "open" or "strict"`
	if err := r.replace("shelly-manager.yaml", good, bad); err != nil {
		return "", err
	}
	if err := r.apply(ctx); err != nil {
		return "", err
	}
	err := waitFor(ctx, 5*time.Minute, "the log says why", func(ctx context.Context) error {
		log, logErr := r.typed(ctx, serverLog)
		if logErr == nil && !strings.Contains(log, reason) {
			logErr = fmt.Errorf("the log does not hold %s", reason)
		}
		return logErr
	})
	if err != nil {
		return "", err
	}
	if status, _, _, apiErr := r.s.k.api(ctx, http.MethodGet, "/readyz", "", nil); apiErr == nil && status == http.StatusOK {
		return "", errors.New("a server still answers with the wrong setting applied")
	}
	if err = r.replace("shelly-manager.yaml", bad, good); err != nil {
		return "", err
	}
	if err = r.apply(ctx); err != nil {
		return "", err
	}
	if err = r.running(ctx); err != nil {
		return "", err
	}
	return "no server, the log said why, the corrected file brought it back", r.s.records(ctx, []string{installed}, nil)
}

// restore puts the backup back on the stopped installation, as "Restore" says.
func (r *direct) restore(ctx context.Context) (string, error) {
	switch d := r.s.db.(type) {
	case *sqlite:
		return "restored " + d.copied + " with restore-job.yaml", d.restore(ctx, filepath.Join(r.dir, "release"), d.copied, true)
	case *postgres:
		return d.restore(ctx)
	}
	return "", errors.New("no restore for this database")
}

func (r *direct) goBack(ctx context.Context) (string, error) {
	s := r.s
	if err := s.record(ctx, upgraded); err != nil {
		return "", err
	}
	if err := s.records(ctx, []string{installed, s.dumped, upgraded}, nil); err != nil {
		return "", err
	}
	if err := r.stop(ctx); err != nil {
		return "", err
	}
	// With the release folder of the version that ran last.
	how, err := r.restore(ctx)
	if err != nil {
		return "", err
	}
	s.tag = previous
	if err = r.get(ctx, s.tag); err != nil {
		return "", err
	}
	if err = r.apply(ctx); err != nil {
		return "", err
	}
	if err = r.running(ctx); err != nil {
		return "", err
	}
	there, gone := s.restored()
	return how + ", older version running", s.records(ctx, there, gone)
}

// gone waits until none of the kinds is left in the namespace.
func (r *direct) gone(ctx context.Context, kinds string) error {
	return waitFor(ctx, 5*time.Minute, "no "+kinds+" left", func(ctx context.Context) error {
		left, err := r.s.k.names(ctx, kinds)
		if err == nil && len(left) > 0 {
			err = fmt.Errorf("still there: %s", strings.Join(left, " "))
		}
		return err
	})
}

func (r *direct) removeAndInstall(ctx context.Context) (string, error) {
	s := r.s
	one := s.replicas() == 1
	if _, err := r.typed(ctx, removeMine); err != nil {
		return "", err
	}
	if err := r.gone(ctx, "deployments,services"); err != nil {
		return "", err
	}
	kept := []string{"secret/" + keysSecret}
	if one {
		kept = append(kept, "pvc/"+claim)
	}
	if _, err := s.k.ns(ctx, append(append([]string{"get"}, kept...), "--output", "name")...); err != nil {
		return "", fmt.Errorf("delete -k mine did not keep them: %w", err)
	}
	if err := r.apply(ctx); err != nil {
		return "", err
	}
	if err := r.running(ctx); err != nil {
		return "", err
	}
	if err := s.records(ctx, []string{installed}, nil); err != nil {
		return "", err
	}
	note := "the Secret stayed, the record is there after apply -k mine"
	if !one {
		return note, nil
	}
	if _, err := r.typed(ctx, removeMine); err != nil {
		return "", err
	}
	if _, err := r.typed(ctx, removeStorage); err != nil {
		return "", err
	}
	return note + "; delete -k mine/storage removed the claim", r.gone(ctx, "persistentvolumeclaims")
}

// storage installs a default StorageClass: all a cluster needs here. Talos has none of its own, and no Flux is
// installed.
func (e *environment) storage(ctx context.Context) error {
	dir := filepath.Join(e.dir, "platform")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if _, err := download(ctx, localPathURL, localPathSum, dir); err != nil {
		return err
	}
	kustomization := strings.ReplaceAll(localPathKustomization, "BUSYBOX", busyboxImage)
	if err := os.WriteFile(filepath.Join(dir, "kustomization.yaml"), []byte(kustomization), 0o600); err != nil {
		return err
	}
	if _, err := e.kube.ctl(ctx, "apply", "--kustomize", dir); err != nil {
		return err
	}
	_, err := e.kube.ctl(ctx, "wait", "--for=condition=Available", "--timeout=8m", "--namespace", "local-path-storage",
		"deployment", "--all")
	return err
}

// kubectlProofs are the setup steps and the proofs of --route kubectl.
func (s *installation) kubectlProofs() []proof {
	e := s.e
	r := &direct{s: s, dir: filepath.Join(e.dir, "shelly")}
	s.parameters = map[string]any{}
	if e.database == "postgres" {
		s.parameters["replicas"] = 2
	}
	step := func(name string, limit time.Duration, do func(context.Context) error) proof {
		return proof{name: "setup: " + name, limit: limit, run: func(ctx context.Context) (string, error) {
			return "", do(ctx)
		}}
	}
	proofs := []proof{
		step("cluster", 15*time.Minute, e.createCluster),
		step("registry", 5*time.Minute, e.startRegistry),
		step("images", 30*time.Minute, e.buildImages),
		step("storage", 10*time.Minute, e.storage),
		step("releases", 5*time.Minute, e.releases),
		step("page", time.Minute, func(context.Context) error {
			content, err := os.ReadFile(filepath.Join(e.repo, kubectlGuide))
			r.page = string(content)
			return err
		}),
		{"install", 15 * time.Minute, r.install},
		{"change a setting", 10 * time.Minute, r.changeSetting},
		{"restart after a changed Secret", 10 * time.Minute, r.changedSecret},
		{"stop, and start with apply", 10 * time.Minute, r.stopAndStart},
		{"upgrade", 15 * time.Minute, r.upgrade},
		{"go back to the older files, restore first", 20 * time.Minute, r.olderFiles},
	}
	if e.database == "sqlite" {
		proofs = append(proofs, proof{"a wrong setting", 10 * time.Minute, r.wrongSetting})
	}
	return append(proofs,
		proof{"go back from a backup", 20 * time.Minute, r.goBack},
		proof{"remove and install again", 15 * time.Minute, r.removeAndInstall},
	)
}
