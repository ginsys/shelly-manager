package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	keysSecret = "shelly-manager-keys" //nolint:gosec // the name of a Secret, not a key
	claim      = "shelly-manager-data"
	// waiting is what the server logs while step 4 cannot take SQLite's write lock.
	waiting = "waiting for a lock for upgrade step 4"
	// guarded is a route that answers 401 without the admin key.
	guarded = "/api/v1/export/plugins"
)

// sqliteRun is what the SQLite proofs know from one another.
type sqliteRun struct {
	e          *environment
	k          *kube
	key        string
	tag        string
	parameters map[string]any
	backup     string // the file name of the backup taken before the upgrade
}

func (s *sqliteRun) proofs() []proof {
	return []proof{
		{"install", 15 * time.Minute, s.install},
		{"change a parameter", 10 * time.Minute, s.changeParameter},
		{"refused parameter", 5 * time.Minute, s.refusedParameter},
		{"restart after a changed Secret", 10 * time.Minute, s.changedSecret},
		{"stop and start", 10 * time.Minute, s.stopAndStart},
		{"refused upgrade", 10 * time.Minute, s.refusedUpgrade},
		{"interrupted upgrade", 20 * time.Minute, s.interruptedUpgrade},
		{"go back from a backup", 20 * time.Minute, s.goBack},
		{"remove and install again", 15 * time.Minute, s.removeAndInstall},
	}
}

func newKey() (string, error) {
	random := make([]byte, 32)
	_, err := rand.Read(random)
	return hex.EncodeToString(random), err
}

// objects are the three objects an administrator writes, without the signature check: the test registry holds
// no signatures.
func (s *sqliteRun) objects() (string, error) {
	values, err := json.Marshal(s.parameters)
	if err != nil {
		return "", err
	}
	return `apiVersion: source.toolkit.fluxcd.io/v1
kind: OCIRepository
metadata: {name: shelly-manager, namespace: shelly-manager}
spec:
  interval: 10m
  url: oci://` + inCluster + `/shelly-manager/deploy
  ref: {tag: ` + s.tag + `}
---
apiVersion: kustomize.toolkit.fluxcd.io/v1
kind: Kustomization
metadata: {name: shelly-manager-install, namespace: shelly-manager}
spec:
  interval: 10m
  sourceRef: {kind: OCIRepository, name: shelly-manager}
  path: ./install
  targetNamespace: shelly-manager
  serviceAccountName: shelly-manager-reconciler
  prune: true
  wait: true
  timeout: 45m
---
apiVersion: fluxcd.controlplane.io/v1
kind: ResourceSetInputProvider
metadata: {name: shelly-manager, namespace: shelly-manager}
spec:
  type: Static
  defaultValues: ` + string(values) + "\n", nil
}

func (s *sqliteRun) applyObjects(ctx context.Context) error {
	manifest, err := s.objects()
	if err != nil {
		return err
	}
	return s.k.apply(ctx, manifest)
}

// running reports an error until the server of the version runs with these parameters and Flux says so.
func (s *sqliteRun) running(ctx context.Context, version string) (server, error) {
	got, err := s.k.server(ctx)
	if err != nil {
		return got, err
	}
	if want := serverImage(inCluster, version); got.image != want {
		return got, fmt.Errorf("the Deployment names %s, not %s", got.image, want)
	}
	if !strings.HasPrefix(got.settings, "shelly-manager-settings-"+version+"-") {
		return got, fmt.Errorf("the Deployment reads %s", got.settings)
	}
	return got, errors.Join(
		s.k.readyCondition(ctx, "resourceset", "shelly-manager"),
		s.k.readyCondition(ctx, "kustomization", "shelly-manager-app"),
		s.k.readyCondition(ctx, "kustomization", "shelly-manager-install"),
	)
}

func (s *sqliteRun) waitRunning(ctx context.Context, version string) (server, error) {
	var got server
	err := waitFor(ctx, 12*time.Minute, "the server of "+version+" runs", func(ctx context.Context) (err error) {
		got, err = s.running(ctx, version)
		return err
	})
	return got, err
}

func (s *sqliteRun) status(ctx context.Context, method, path, key string, body []byte, want int) ([]byte, error) {
	got, _, content, err := s.k.api(ctx, method, path, key, body)
	if err != nil {
		return nil, err
	}
	if got != want {
		return content, fmt.Errorf("%s %s answered %d, not %d: %.300s", method, path, got, want, content)
	}
	return content, nil
}

// record writes a configuration template: a row that shows what the database kept.
func (s *sqliteRun) record(ctx context.Context, name string) error {
	_, err := s.status(ctx, http.MethodPost, "/api/v1/config/templates", s.key,
		[]byte(`{"name":"`+name+`","scope":"global","config":{}}`), http.StatusCreated)
	return err
}

// records checks which of the written rows are there and which are not.
func (s *sqliteRun) records(ctx context.Context, there, gone []string) error {
	content, err := s.status(ctx, http.MethodGet, "/api/v1/config/templates", s.key, nil, http.StatusOK)
	if err != nil {
		return err
	}
	for _, name := range there {
		if !bytes.Contains(content, []byte(`"`+name+`"`)) {
			return fmt.Errorf("the record %q is not there: %.300s", name, content)
		}
	}
	for _, name := range gone {
		if bytes.Contains(content, []byte(`"`+name+`"`)) {
			return fmt.Errorf("the record %q is still there", name)
		}
	}
	return nil
}

// createSecret runs the command of the guide that creates the Secret of the admin key; the key goes to kubectl
// on its standard input.
func (s *sqliteRun) createSecret(ctx context.Context, more ...string) (string, error) {
	return s.k.hidden(ctx, []byte(s.key), slices.Concat([]string{"--namespace", namespace, "create", "secret", "generic",
		keysSecret, "--from-file=admin-api-key=/dev/stdin"}, more)...)
}

// changeSecret replaces the key in the Secret that is there.
func (s *sqliteRun) changeSecret(ctx context.Context) error {
	manifest, err := s.createSecret(ctx, "--dry-run=client", "--output", "yaml")
	if err != nil {
		return err
	}
	_, err = s.k.hidden(ctx, []byte(manifest), "--namespace", namespace, "apply", "--filename", "-")
	return err
}

// reconciler reports an error unless the package's own objects run as the limited account.
func (s *sqliteRun) reconciler(ctx context.Context) error {
	var list struct {
		Items []struct {
			Kind     string
			Metadata struct{ Name string }
			Spec     struct{ ServiceAccountName string }
		}
	}
	if err := s.k.get(ctx, &list, "kustomizations,resourcesets"); err != nil {
		return err
	}
	// The administrator's own Kustomization, the ResourceSet and at least one Kustomization it made.
	if len(list.Items) < 3 {
		return fmt.Errorf("expected at least three Flux objects, not %d", len(list.Items))
	}
	for _, o := range list.Items {
		if o.Spec.ServiceAccountName != "shelly-manager-reconciler" {
			return fmt.Errorf("%s %s runs as %q", o.Kind, o.Metadata.Name, o.Spec.ServiceAccountName)
		}
	}
	return nil
}

// install follows docs/guides/kubernetes.md.
func (s *sqliteRun) install(ctx context.Context) (string, error) {
	s.k, s.tag = s.e.kube, previous
	s.parameters = map[string]any{
		"adminKeySecret": keysSecret,
		"discovery":      map[string]any{"networks": []string{scanRange}},
		"source":         map[string]any{"url": "oci://" + inCluster + "/shelly-manager/deploy", "verify": false},
	}
	var err error
	if s.key, err = newKey(); err != nil {
		return "", err
	}
	if _, err = s.k.ctl(ctx, "create", "namespace", namespace); err != nil {
		return "", err
	}
	dir, err := s.e.pull(ctx, s.tag)
	if err != nil {
		return "", err
	}
	if _, err = s.k.ns(ctx, "apply", "--kustomize", filepath.Join(dir, "prerequisites")); err != nil {
		return "", err
	}
	if _, err = s.createSecret(ctx); err != nil {
		return "", err
	}
	stored, err := s.k.ns(ctx, "get", "secret", keysSecret, "--output", "jsonpath={.data.admin-api-key}")
	if err != nil {
		return "", err
	}
	if decoded, decodeErr := base64.StdEncoding.DecodeString(stored); decodeErr != nil || string(decoded) != s.key {
		return "", errors.New("the key read back from the Secret is not the one written")
	}
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	// The wait of the guide. It needs the object to be there, which it is after the apply.
	if _, err = s.k.ns(ctx, "wait", "--for=condition=Ready", "kustomization/shelly-manager-install", "--timeout=45m"); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	if _, err = s.status(ctx, http.MethodGet, "/readyz", "", nil, http.StatusOK); err != nil {
		return "", err
	}
	if err = s.reconciler(ctx); err != nil {
		return "", err
	}
	if err = s.record(ctx, "written-at-install"); err != nil {
		return "", err
	}
	return "previous version, Flux as shelly-manager-reconciler", s.records(ctx, []string{"written-at-install"}, nil)
}

func (s *sqliteRun) changeParameter(ctx context.Context) (string, error) {
	before, err := s.running(ctx, s.tag)
	if err != nil {
		return "", err
	}
	pods, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	s.parameters["settings"] = map[string]any{"logging": map[string]any{"level": "debug"}}
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	var got server
	err = waitFor(ctx, 8*time.Minute, "pods with the new settings file", func(ctx context.Context) (runErr error) {
		got, runErr = s.running(ctx, s.tag)
		if runErr != nil {
			return runErr
		}
		if got.settings == before.settings {
			return fmt.Errorf("still %s", got.settings)
		}
		now, uidErr := s.k.uids(ctx)
		if uidErr == nil && now == pods {
			return errors.New("the pods were not replaced")
		}
		return uidErr
	})
	if err != nil {
		return "", err
	}
	var file struct{ Data map[string]string }
	if err = s.k.get(ctx, &file, "configmap", got.settings); err != nil {
		return "", err
	}
	var settings struct{ Logging struct{ Level string } }
	if err = yaml.Unmarshal([]byte(file.Data["shelly-manager.yaml"]), &settings); err != nil {
		return "", err
	}
	if settings.Logging.Level != "debug" {
		return "", fmt.Errorf("the settings file of the new pods has the log level %q, not debug", settings.Logging.Level)
	}
	err = waitFor(ctx, 3*time.Minute, "the old settings file is removed", func(ctx context.Context) error {
		names, listErr := s.k.names(ctx, "configmaps")
		if listErr != nil {
			return listErr
		}
		for _, name := range names {
			if name == "configmap/"+before.settings {
				return fmt.Errorf("%s is still there", name)
			}
		}
		return nil
	})
	return "new settings file, pods replaced, old file removed", err
}

// unchanged looks that the pods are the same ones.
func (s *sqliteRun) unchanged(ctx context.Context, pods string) error {
	now, err := s.k.uids(ctx)
	if err != nil {
		return err
	}
	if now != pods {
		return fmt.Errorf("the pods were replaced: %s, before %s", now, pods)
	}
	return nil
}

func (s *sqliteRun) refusedParameter(ctx context.Context) (string, error) {
	pods, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	s.parameters["replicas"] = 2
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	const message = "replicas: SQLite supports exactly 1"
	err = waitFor(ctx, 3*time.Minute, "the ResourceSet refuses", func(ctx context.Context) error {
		return s.k.refusal(ctx, "resourceset", "shelly-manager", message)
	})
	if err != nil {
		return "", err
	}
	if err = s.unchanged(ctx, pods); err != nil {
		return "", err
	}
	delete(s.parameters, "replicas")
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	return "ResourceSet said \"" + message + "\", pods unchanged", s.unchanged(ctx, pods)
}

// reconcile asks Flux to apply again now, and waits until it has.
func (s *sqliteRun) reconcile(ctx context.Context) error {
	at := time.Now().Format(time.RFC3339Nano)
	targets := []string{"resourceset/shelly-manager", "kustomization/shelly-manager-app", "kustomization/shelly-manager-install"}
	if _, err := s.k.ns(ctx, append(append([]string{"annotate", "--overwrite"}, targets...), "reconcile.fluxcd.io/requestedAt="+at)...); err != nil {
		return err
	}
	return waitFor(ctx, 3*time.Minute, "Flux applied again", func(ctx context.Context) error {
		for _, target := range targets {
			var o object
			if err := s.k.get(ctx, &o, target); err != nil {
				return err
			}
			if o.Status.LastHandledReconcileAt != at {
				return fmt.Errorf("%s has not yet", target)
			}
		}
		return nil
	})
}

func (s *sqliteRun) changedSecret(ctx context.Context) (string, error) {
	old := s.key
	pods, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	if s.key, err = newKey(); err != nil {
		return "", err
	}
	if err = s.changeSecret(ctx); err != nil {
		return "", err
	}
	// A changed Secret replaces no pod: the old key still works until the restart.
	if _, err = s.status(ctx, http.MethodGet, guarded, old, nil, http.StatusOK); err != nil {
		return "", fmt.Errorf("before the restart: %w", err)
	}
	original, err := s.k.replicaSet(ctx)
	if err != nil {
		return "", err
	}
	// The command of the guide. Without this field manager Flux takes the restart back at its next apply.
	if _, err = s.k.ns(ctx, "rollout", "restart", "deployment/shelly-manager", "--field-manager=flux-client-side-apply"); err != nil {
		return "", err
	}
	if _, err = s.k.ns(ctx, "rollout", "status", "deployment/shelly-manager", "--timeout=5m"); err != nil {
		return "", err
	}
	restarted, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	if restarted == pods {
		return "", errors.New("the restart replaced no pod")
	}
	if _, err = s.status(ctx, http.MethodGet, guarded, old, nil, http.StatusUnauthorized); err != nil {
		return "", err
	}
	if _, err = s.status(ctx, http.MethodGet, guarded, s.key, nil, http.StatusOK); err != nil {
		return "", err
	}
	renewed, err := s.k.replicaSet(ctx)
	if err != nil {
		return "", err
	}
	// A pod that was replaced for another reason reads the new key too: the restart made a new ReplicaSet.
	if renewed == original {
		return "", fmt.Errorf("the restart made no new ReplicaSet, it is still %s", original)
	}
	if err = s.reconcile(ctx); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	applied, err := s.k.replicaSet(ctx)
	if err != nil {
		return "", err
	}
	sets := fmt.Sprintf("ReplicaSet %s before, %s after the restart, %s after Flux applied again", original, renewed, applied)
	if applied != renewed {
		return "", errors.New("Flux undid the restart: " + sets)
	}
	return "old key 401, new key 200, " + sets, s.unchanged(ctx, restarted)
}

func (s *sqliteRun) stop(ctx context.Context) error {
	s.parameters["stopped"] = true
	if err := s.applyObjects(ctx); err != nil {
		return err
	}
	// The Deployment asks for none too: a pod that is only being replaced is also gone for a moment.
	return waitFor(ctx, 8*time.Minute, "no server pod is left", func(ctx context.Context) error {
		got, err := s.running(ctx, s.tag)
		if err != nil {
			return err
		}
		if got.want != 0 {
			return fmt.Errorf("%d pods wanted", got.want)
		}
		pods, err := s.k.pods(ctx)
		if err == nil && len(pods) > 0 {
			err = fmt.Errorf("%d pods", len(pods))
		}
		return err
	})
}

func (s *sqliteRun) start(ctx context.Context) error {
	delete(s.parameters, "stopped")
	if err := s.applyObjects(ctx); err != nil {
		return err
	}
	return waitFor(ctx, 8*time.Minute, "the server runs again", func(ctx context.Context) error {
		got, err := s.running(ctx, s.tag)
		if err == nil && got.want != 1 {
			err = fmt.Errorf("%d pods wanted", got.want)
		}
		return err
	})
}

func (s *sqliteRun) stopAndStart(ctx context.Context) (string, error) {
	if err := s.stop(ctx); err != nil {
		return "", err
	}
	if err := s.start(ctx); err != nil {
		return "", err
	}
	return "no pod while stopped, the record is there after the start", s.records(ctx, []string{"written-at-install"}, nil)
}

func (s *sqliteRun) refusedUpgrade(ctx context.Context) (string, error) {
	pods, err := s.k.uids(ctx)
	if err != nil {
		return "", err
	}
	old := s.tag
	s.tag = refusing
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	const message = "this release refuses your parameters"
	err = waitFor(ctx, 5*time.Minute, "the new version refuses", func(ctx context.Context) error {
		return s.k.refusal(ctx, "resourceset", "shelly-manager", message)
	})
	if err != nil {
		return "", err
	}
	got, err := s.k.server(ctx)
	if err != nil {
		return "", err
	}
	if got.image != serverImage(inCluster, old) {
		return "", fmt.Errorf("the refused version changed the image to %s", got.image)
	}
	if err = s.unchanged(ctx, pods); err != nil {
		return "", err
	}
	s.tag = old
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	return "ResourceSet showed the reason, pods unchanged, the old tag recovered", s.unchanged(ctx, pods)
}

// takeBackup makes a backup the way the Backup Management page does, and downloads it.
func (s *sqliteRun) takeBackup(ctx context.Context) error {
	content, err := s.status(ctx, http.MethodPost, "/api/v1/export/backup", s.key,
		[]byte(`{"name":"before-the-upgrade","format":"sqlite","config":{"output_path":"./data/backups"}}`), http.StatusOK)
	if err != nil {
		return err
	}
	var created struct {
		Data struct {
			Success  bool   `json:"success"`
			ExportID string `json:"export_id"`
		} `json:"data"`
	}
	if err = json.Unmarshal(content, &created); err != nil || created.Data.ExportID == "" || !created.Data.Success {
		return fmt.Errorf("no backup was made: %.500s", content)
	}
	status, header, file, err := s.k.api(ctx, http.MethodGet, "/api/v1/export/backup/"+created.Data.ExportID+"/download", s.key, nil)
	if err != nil {
		return err
	}
	_, params, err := mime.ParseMediaType(header.Get("Content-Disposition"))
	if status != http.StatusOK || err != nil || params["filename"] == "" || len(file) == 0 {
		return fmt.Errorf("the backup was not downloaded: %d %q", status, header.Get("Content-Disposition"))
	}
	s.backup = filepath.Base(params["filename"])
	return os.WriteFile(filepath.Join(s.e.dir, s.backup), file, 0o600)
}

// hold keeps SQLite's write lock from a pod of its own on the server's volume.
func (s *sqliteRun) hold(ctx context.Context) error {
	err := s.k.apply(ctx, `apiVersion: v1
kind: Pod
metadata: {name: hold, namespace: shelly-manager}
spec:
  restartPolicy: Never
  securityContext: {runAsNonRoot: true, runAsUser: 10001, fsGroup: 10001, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: hold
      image: `+inCluster+`/helper:test
      args: ["hold-sqlite", "/data/shelly.db"]
      securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: ["ALL"]}}
      volumeMounts: [{name: data, mountPath: /data}]
  volumes:
    - name: data
      persistentVolumeClaim: {claimName: `+claim+`}
`)
	if err != nil {
		return err
	}
	return waitFor(ctx, 3*time.Minute, "the lock is held", func(ctx context.Context) error {
		log, logErr := s.k.ns(ctx, "logs", "pod/hold")
		if logErr == nil && !strings.Contains(log, "holding") {
			logErr = errors.New("not yet")
		}
		return logErr
	})
}

// waitingPod finds the pod of the version that says it waits for the lock.
func (s *sqliteRun) waitingPod(ctx context.Context, version string) (string, error) {
	pods, err := s.k.pods(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range pods {
		if p.Metadata.DeletionTimestamp != nil || len(p.Spec.Containers) != 1 || p.Spec.Containers[0].Image != serverImage(inCluster, version) {
			continue
		}
		log, logErr := s.k.ns(ctx, "logs", p.Metadata.Name)
		if logErr == nil && strings.Contains(log, waiting) {
			return p.Metadata.Name, nil
		}
	}
	return "", fmt.Errorf("no pod of %s says %q", version, waiting)
}

func (s *sqliteRun) interruptedUpgrade(ctx context.Context) (string, error) {
	if err := s.takeBackup(ctx); err != nil {
		return "", err
	}
	before, err := s.running(ctx, s.tag)
	if err != nil {
		return "", err
	}
	if err = s.hold(ctx); err != nil {
		return "", err
	}
	s.tag = next
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	var victim string
	err = waitFor(ctx, 8*time.Minute, "the new server waits for the lock", func(ctx context.Context) (err error) {
		victim, err = s.waitingPod(ctx, next)
		return err
	})
	if err != nil {
		return "", err
	}
	// The old settings file stays as long as the new pods are not healthy.
	if _, err = s.k.ns(ctx, "get", "configmap", before.settings); err != nil {
		return "", fmt.Errorf("the old settings file went before the new server was healthy: %w", err)
	}
	// A server that said it waits and then ended by itself was not killed while it waited.
	var waits pod
	if err = s.k.get(ctx, &waits, "pod", victim); err != nil {
		return "", err
	}
	if c := waits.Status.ContainerStatuses; len(c) != 1 || c[0].State.Running == nil || c[0].RestartCount != 0 {
		return "", fmt.Errorf("the server that waited has ended or restarted: %s", waits.Status.Phase)
	}
	// Not forced: a forced delete returns while the container still runs, and then it can take the released lock
	// and finish the upgrade. Without it the pod stays listed until the container is dead. The server handles no
	// stop signal before it serves, so the upgrade is cut off where it waits.
	if err = s.k.remove(ctx, []string{"pod/" + victim}, "--grace-period=1"); err != nil {
		return "", err
	}
	if err = s.k.remove(ctx, []string{"pod/hold"}); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	// The check of the guide after an upgrade.
	if _, err = s.k.ns(ctx, "rollout", "status", "deployment/shelly-manager", "--timeout=5m"); err != nil {
		return "", err
	}
	pods, err := s.k.pods(ctx)
	if err != nil || len(pods) != 1 || pods[0].Metadata.Name == victim {
		return "", fmt.Errorf("expected one new pod in place of %s: %v %w", victim, pods, err)
	}
	log, err := s.k.ns(ctx, "logs", pods[0].Metadata.Name)
	if err != nil {
		return "", err
	}
	finished := func(line string) bool {
		return strings.Contains(line, "Database upgrade step finished") && strings.Contains(line, "websocket keys")
	}
	if !slices.ContainsFunc(strings.Split(log, "\n"), finished) {
		return "", errors.New("the new pod does not say it finished step 4 (websocket keys)")
	}
	return "killed while the upgrade waited for the lock; the next pod finished step 4",
		s.records(ctx, []string{"written-at-install"}, nil)
}

// restore runs restore-job.yaml on the volume for one backup file, as the guide says.
func (s *sqliteRun) restore(ctx context.Context, packageDir, file string) error {
	path := filepath.Join(packageDir, "restore-job.yaml")
	job, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// The two changes the guide asks for: the file name, and the image of a private registry.
	manifest := strings.Replace(string(job), "ghcr.io/ginsys/shelly-manager:v0.0.0", serverImage(inCluster, s.tag), 1)
	manifest = strings.Replace(manifest, "/BACKUP-FILE-NAME", "/"+file, 1)
	if !strings.Contains(manifest, serverImage(inCluster, s.tag)) || !strings.Contains(manifest, "/"+file) {
		return errors.New("restore-job.yaml has no image or file name to replace")
	}
	if err = os.WriteFile(path, []byte(manifest), 0o600); err != nil {
		return err
	}
	restoreJob := []string{"job", "shelly-manager-restore"}
	if err = s.k.remove(ctx, restoreJob, "--ignore-not-found"); err != nil {
		return err
	}
	if _, err = s.k.ns(ctx, "apply", "--filename", path); err != nil {
		return err
	}
	// The guide watches the pods of the Job until one says Completed or Error.
	phase := ""
	err = waitFor(ctx, 5*time.Minute, "the restore pod ends", func(ctx context.Context) error {
		var list struct{ Items []pod }
		if getErr := s.k.get(ctx, &list, "pods", "--selector", "job-name=shelly-manager-restore"); getErr != nil {
			return getErr
		}
		// One pod, so that the guide's "logs job/..." below reads the pod whose end is read here.
		if len(list.Items) == 1 {
			if phase = list.Items[0].Status.Phase; phase == "Succeeded" || phase == "Failed" {
				return nil
			}
		}
		return fmt.Errorf("the Job has not ended with one pod, %d there", len(list.Items))
	})
	if err != nil {
		return err
	}
	log, err := s.k.ns(ctx, "logs", "job/shelly-manager-restore")
	if err != nil {
		return err
	}
	if phase != "Succeeded" || !strings.Contains(log, "Restored") {
		return fmt.Errorf("the restore did not succeed, its pod is %s: %s", phase, log)
	}
	return s.k.remove(ctx, restoreJob)
}

// goBack follows "Go back" of docs/guides/kubernetes-upgrade-and-recovery.md. The restored file first goes
// onto the volume with "kubectl cp", as for a backup that is only on your machine.
func (s *sqliteRun) goBack(ctx context.Context) (string, error) {
	if err := s.record(ctx, "written-after-upgrade"); err != nil {
		return "", err
	}
	// Both rows are there now; only the earlier one may be there at the end.
	if err := s.records(ctx, []string{"written-at-install", "written-after-upgrade"}, nil); err != nil {
		return "", err
	}
	copied := "copied-" + s.backup
	pods, err := s.k.pods(ctx)
	if err != nil || len(pods) != 1 {
		return "", fmt.Errorf("expected one server pod: %d %w", len(pods), err)
	}
	if _, err = s.k.ns(ctx, "cp", filepath.Join(s.e.dir, s.backup), pods[0].Metadata.Name+":/data/exports/data/backups/"+copied); err != nil {
		return "", err
	}
	dir, err := s.e.pull(ctx, s.tag)
	if err != nil {
		return "", err
	}
	if err = s.stop(ctx); err != nil {
		return "", err
	}
	if err = s.restore(ctx, dir, copied); err != nil {
		return "", err
	}
	// The older tag first, still stopped: the newer server must not upgrade the restored database again.
	s.tag = previous
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	err = waitFor(ctx, 8*time.Minute, "the Deployment names the older image", func(ctx context.Context) error {
		got, runErr := s.running(ctx, s.tag)
		if runErr == nil && got.want != 0 {
			runErr = fmt.Errorf("%d pods wanted", got.want)
		}
		return runErr
	})
	if err != nil {
		return "", err
	}
	if err = s.start(ctx); err != nil {
		return "", err
	}
	return "restored " + s.backup + " with restore-job.yaml, older tag running",
		s.records(ctx, []string{"written-at-install"}, []string{"written-after-upgrade"})
}

func (s *sqliteRun) removeAndInstall(ctx context.Context) (string, error) {
	three := []string{"ocirepository/shelly-manager", "kustomization/shelly-manager-install", "resourcesetinputprovider/shelly-manager"}
	if err := s.k.remove(ctx, three, "--wait", "--timeout=5m"); err != nil {
		return "", err
	}
	err := waitFor(ctx, 5*time.Minute, "the installation is gone", func(ctx context.Context) error {
		left, listErr := s.k.names(ctx, "deployments,resourcesets,kustomizations,ocirepositories,services")
		if listErr != nil {
			return listErr
		}
		// The settings file of the installation goes too; the namespace's own ConfigMaps stay.
		files, listErr := s.k.names(ctx, "configmaps")
		for _, name := range files {
			if strings.HasPrefix(name, "configmap/shelly-manager-settings-") {
				left = append(left, name)
			}
		}
		if listErr == nil && len(left) > 0 {
			listErr = fmt.Errorf("still there: %s", strings.Join(left, " "))
		}
		return listErr
	})
	if err != nil {
		return "", err
	}
	if _, err = s.k.ns(ctx, "get", "pvc", claim); err != nil {
		return "", fmt.Errorf("the volume did not stay: %w", err)
	}
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	return "the volume stayed, the record is there after the new installation",
		s.records(ctx, []string{"written-at-install"}, nil)
}
