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
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	keysSecret = "shelly-manager-keys" //nolint:gosec // the name of a Secret, not a key
	// encryptionSecret holds the key of the database's passwords.
	encryptionSecret = "shelly-manager-encryption" //nolint:gosec // the name of a Secret, not a key
	// encrypted is what a server logs once it has encrypted what was stored.
	encrypted = "Stored passwords are now encrypted with key "
	// waiting is what the server logs while step 4 cannot write to the database.
	waiting = "waiting for a lock for upgrade step 4"
	// guarded is a route that answers 401 without the admin key.
	guarded = "/api/v1/export/backups"
	// installed and upgraded are the records that show what the database kept.
	installed = "written-at-install"
	upgraded  = "written-after-upgrade"
	// documentedRow is written with the MySQL connection text in the documented form.
	documentedRow = "written-with-documented-dsn"
)

// database is what differs between the databases. The proofs they share read it from here.
type database interface {
	// proofs lists what is checked for this database, in the order it is checked.
	proofs() []proof
	// parameters are those an administrator adds for this database.
	parameters() map[string]any
	// prepare makes what an administrator has before the installation: the database and its Secrets.
	prepare(ctx context.Context) error
	// backup backs the database up as the guide says, and keeps what stopAndRestore needs.
	backup(ctx context.Context) error
	// stopAndRestore stops the server and puts the backup back, as the guide says. The server stays stopped.
	stopAndRestore(ctx context.Context) (how string, err error)
	// hold keeps a lock that lets upgrade step 4 wait, until release is called.
	hold(ctx context.Context) (release func(context.Context) error, err error)
	// stayed reports an error unless a removal left the data there.
	stayed(ctx context.Context) error
	// rows is what the proofs write and look for in this database.
	rows() rows
}

// rows are the entries of one list of the API: the path, and the body that adds one of a name.
type rows struct {
	path string
	body func(name string) string
}

var templateRows = rows{"/api/v1/config/templates/new", func(name string) string {
	return `{"name":"` + name + `","scope":"global","config":{}}`
}}

// deviceRows are for the databases that the previous version shares with others: on PostgreSQL it cannot list a
// template. The addresses are in the range the server may scan, which holds nothing, and the generation is
// given, so no device is asked for it.
var deviceRows = rows{"/api/v1/devices", func(name string) string {
	host := map[string]int{installed: 249, upgraded: 250, documentedRow: 251}[name]
	if n, ok := strings.CutPrefix(name, beforeBackup); ok {
		number, _ := strconv.Atoi(n)
		host = 251 + number // a run backs up three times at most
	}
	return fmt.Sprintf(`{"ip":"10.59.0.%d","mac":"02:00:00:00:00:%02X","type":"SHSW-1","name":%q,"settings":"{\"gen\":2}"}`,
		host, host, name)
}}

// installation is what the proofs know from one another.
type installation struct {
	e          *environment
	k          *kube
	db         database
	key        string
	tag        string
	parameters map[string]any
	backups    int
	agentKey   string
	dumped     string // the row written before the last backup
}

func newKey() (string, error) {
	random := make([]byte, 32)
	_, err := rand.Read(random)
	return hex.EncodeToString(random), err
}

// objects are the three objects an administrator writes, without the signature check: the test registry holds
// no signatures.
func (s *installation) objects() (string, error) {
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

func (s *installation) applyObjects(ctx context.Context) error {
	manifest, err := s.objects()
	if err != nil {
		return err
	}
	return s.k.apply(ctx, manifest)
}

// running reports an error until the server of the version runs with these parameters and Flux says so.
func (s *installation) running(ctx context.Context, version string) (server, error) {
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

func (s *installation) waitRunning(ctx context.Context, version string) (server, error) {
	var got server
	err := waitFor(ctx, 12*time.Minute, "the server of "+version+" runs", func(ctx context.Context) (err error) {
		got, err = s.running(ctx, version)
		return err
	})
	return got, err
}

// replicas is how many server pods the parameters ask for when they are not stopped.
func (s *installation) replicas() int {
	if n, ok := s.parameters["replicas"].(int); ok {
		return n
	}
	return 1
}

func (s *installation) status(ctx context.Context, method, path, key string, body []byte, want int) ([]byte, error) {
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
func (s *installation) record(ctx context.Context, name string) error {
	kind := s.db.rows()
	_, err := s.status(ctx, http.MethodPost, kind.path, s.key, []byte(kind.body(name)), http.StatusCreated)
	return err
}

// records checks which of the written rows are there and which are not.
func (s *installation) records(ctx context.Context, there, gone []string) error {
	content, err := s.status(ctx, http.MethodGet, s.db.rows().path, s.key, nil, http.StatusOK)
	if err != nil {
		return err
	}
	return holds(content, there, gone)
}

// holds reports an error unless the list has the rows of there and none of gone.
func holds(content []byte, there, gone []string) error {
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
func (s *installation) createSecret(ctx context.Context, more ...string) (string, error) {
	return s.k.hidden(ctx, []byte(s.key), slices.Concat([]string{"--namespace", namespace, "create", "secret", "generic",
		keysSecret, "--from-file=admin-api-key=/dev/stdin"}, more)...)
}

// createEncryptionSecret is the guide's command for the Secret of the encryption key.
func (s *installation) createEncryptionSecret(ctx context.Context, more ...string) error {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return err
	}
	_, err := s.k.hidden(ctx, []byte(base64.StdEncoding.EncodeToString(random)), slices.Concat([]string{"--namespace", namespace,
		"create", "secret", "generic", encryptionSecret, "--from-file=encryption-key=/dev/stdin"}, more)...)
	return err
}

// changeSecret replaces the key in the Secret that is there.
func (s *installation) changeSecret(ctx context.Context) error {
	manifest, err := s.createSecret(ctx, "--dry-run=client", "--output", "yaml")
	if err != nil {
		return err
	}
	_, err = s.k.hidden(ctx, []byte(manifest), "--namespace", namespace, "apply", "--filename", "-")
	return err
}

// reconciler reports an error unless the package's own objects run as the limited account.
func (s *installation) reconciler(ctx context.Context) error {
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

// prerequisites pulls the package of the version and applies what the administrator applies by hand.
func (s *installation) prerequisites(ctx context.Context) error {
	dir, err := s.e.pull(ctx, s.tag)
	if err != nil {
		return err
	}
	_, err = s.k.ns(ctx, "apply", "--kustomize", filepath.Join(dir, "prerequisites"))
	return err
}

// install follows docs/guides/kubernetes.md.
func (s *installation) install(ctx context.Context) (string, error) {
	s.k, s.tag = s.e.kube, previous
	s.parameters = map[string]any{
		"adminKeySecret":      keysSecret,
		"encryptionKeySecret": encryptionSecret,
		"discovery":           map[string]any{"networks": []string{scanRange}},
		"source":              map[string]any{"url": "oci://" + inCluster + "/shelly-manager/deploy", "verify": false},
	}
	maps.Copy(s.parameters, s.db.parameters())
	var err error
	if s.key, err = newKey(); err != nil {
		return "", err
	}
	if _, err = s.k.ctl(ctx, "create", "namespace", namespace); err != nil {
		return "", err
	}
	if err = s.prerequisites(ctx); err != nil {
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
	if err = s.createEncryptionSecret(ctx); err != nil {
		return "", err
	}
	if err = s.db.prepare(ctx); err != nil {
		return "", err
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
	if err = s.record(ctx, installed); err != nil {
		return "", err
	}
	return "previous version, Flux as shelly-manager-reconciler", s.records(ctx, []string{installed}, nil)
}

// serverPods are the server pods that are not on their way out.
func (s *installation) serverPods(ctx context.Context) ([]pod, error) {
	pods, err := s.k.pods(ctx)
	return slices.DeleteFunc(pods, func(p pod) bool { return p.Metadata.DeletionTimestamp != nil }), err
}

// mountedLevel reads the log level in the settings file each server pod mounts.
func (s *installation) mountedLevel(ctx context.Context, want string) error {
	pods, err := s.serverPods(ctx)
	if err != nil {
		return err
	}
	if len(pods) != s.replicas() {
		return fmt.Errorf("expected %d server pods, not %d", s.replicas(), len(pods))
	}
	for _, p := range pods {
		file, err := s.k.ns(ctx, "exec", p.Metadata.Name, "--", "cat", "/etc/shelly-manager/shelly-manager.yaml")
		if err != nil {
			return err
		}
		var settings struct{ Logging struct{ Level string } }
		if err = yaml.Unmarshal([]byte(file), &settings); err != nil {
			return err
		}
		if settings.Logging.Level != want {
			return fmt.Errorf("the settings file that %s mounts has the log level %q, not %q", p.Metadata.Name, settings.Logging.Level, want)
		}
	}
	return nil
}

func (s *installation) changeParameter(ctx context.Context) (string, error) {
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
	err = waitFor(ctx, 8*time.Minute, "pods with the new settings file", func(ctx context.Context) error {
		got, runErr := s.running(ctx, s.tag)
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
	if err = s.mountedLevel(ctx, "debug"); err != nil {
		return "", err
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
	return "pods replaced, the file they mount has the new value, old settings file removed", err
}

// unchanged looks that the pods are the same ones.
func (s *installation) unchanged(ctx context.Context, pods string) error {
	now, err := s.k.uids(ctx)
	if err != nil {
		return err
	}
	if now != pods {
		return fmt.Errorf("the pods were replaced: %s, before %s", now, pods)
	}
	return nil
}

// reconcile asks Flux to apply again now, and waits until it has.
func (s *installation) reconcile(ctx context.Context, more ...string) error {
	at := time.Now().Format(time.RFC3339Nano)
	targets := append([]string{"resourceset/shelly-manager", "kustomization/shelly-manager-app", "kustomization/shelly-manager-install"}, more...)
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

// restart replaces the pods with the command of the guide for a changed Secret. Without this field manager Flux
// takes the restart back at its next apply.
func (s *installation) restart(ctx context.Context) error {
	if _, err := s.k.ns(ctx, "rollout", "restart", "deployment/shelly-manager", "--field-manager=flux-client-side-apply"); err != nil {
		return err
	}
	if _, err := s.k.ns(ctx, "rollout", "status", "deployment/shelly-manager", "--timeout=5m"); err != nil {
		return err
	}
	// With a rolling update the old pod can still be ending, and the port forward could still reach it.
	return waitFor(ctx, 8*time.Minute, "the old pods are gone", func(ctx context.Context) error {
		list, listErr := s.k.pods(ctx)
		if listErr == nil && len(list) != s.replicas() {
			listErr = fmt.Errorf("%d pods", len(list))
		}
		return listErr
	})
}

func (s *installation) changedSecret(ctx context.Context) (string, error) {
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
	if err = s.restart(ctx); err != nil {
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

func (s *installation) stop(ctx context.Context) error {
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

// applyStopped applies the tag to a stopped installation and waits until the Deployment names its image: the
// tag and the start reach the cluster as two moves.
func (s *installation) applyStopped(ctx context.Context) error {
	if err := s.applyObjects(ctx); err != nil {
		return err
	}
	return waitFor(ctx, 8*time.Minute, "the Deployment names the image of "+s.tag, func(ctx context.Context) error {
		got, err := s.running(ctx, s.tag)
		if err == nil && got.want != 0 {
			err = fmt.Errorf("%d pods wanted", got.want)
		}
		return err
	})
}

func (s *installation) start(ctx context.Context) error {
	// As the guide says: false, not the parameter taken away.
	s.parameters["stopped"] = false
	if err := s.applyObjects(ctx); err != nil {
		return err
	}
	return waitFor(ctx, 8*time.Minute, "the server runs again", func(ctx context.Context) error {
		got, err := s.running(ctx, s.tag)
		if err == nil && got.want != s.replicas() {
			err = fmt.Errorf("%d pods wanted", got.want)
		}
		return err
	})
}

func (s *installation) stopAndStart(ctx context.Context) (string, error) {
	if err := s.stop(ctx); err != nil {
		return "", err
	}
	if err := s.start(ctx); err != nil {
		return "", err
	}
	return "no pod while stopped, the record is there after the start", s.records(ctx, []string{installed}, nil)
}

// waitingPod finds the pod of the version that says it waits for the lock.
func (s *installation) waitingPod(ctx context.Context, version string) (string, error) {
	pods, err := s.serverPods(ctx)
	if err != nil {
		return "", err
	}
	for _, p := range pods {
		if len(p.Spec.Containers) != 1 || p.Spec.Containers[0].Image != serverImage(inCluster, version) {
			continue
		}
		log, logErr := s.k.ns(ctx, "logs", p.Metadata.Name)
		if logErr == nil && strings.Contains(log, waiting) {
			return p.Metadata.Name, nil
		}
	}
	return "", fmt.Errorf("no pod of %s says %q", version, waiting)
}

// finishedStep4 says whether a log holds the line of the server for a finished step 4.
func finishedStep4(log string) bool {
	return slices.ContainsFunc(strings.Split(log, "\n"), func(line string) bool {
		return strings.Contains(line, "Database upgrade step finished") && strings.Contains(line, "websocket keys")
	})
}

// killedWhileWaiting reports an error unless the container was killed while it still waited. The server handles
// no stop signal before it serves, so a kill leaves 137 (SIGKILL), 143 (SIGTERM) or 2 (SIGTERM as the first
// process of a container), with the reason "Error". A server that ran out of memory leaves 137 too, with
// another reason. A Go panic leaves 2 as well, and a start that gave up leaves 1: the log tells them apart
// from a kill.
func killedWhileWaiting(end ending, log string) error {
	if !slices.Contains([]int{137, 143, 2}, end.ExitCode) {
		return fmt.Errorf("the server that waited ended with exit code %d, which is no kill", end.ExitCode)
	}
	if end.Reason != "Error" {
		return fmt.Errorf("the server that waited ended with the reason %q, which is no kill", end.Reason)
	}
	if !strings.Contains(log, waiting) {
		return errors.New("the log of the killed server does not hold the line that it waits")
	}
	for _, sign := range []string{"panic:", "fatal error:", "Failed to initialize database", "gave up after waiting"} {
		if strings.Contains(log, sign) {
			return fmt.Errorf("the server that waited ended by itself: its log holds %q", sign)
		}
	}
	if finishedStep4(log) {
		return errors.New("the killed server had finished step 4")
	}
	return nil
}

// kill deletes the pod that waits and reports how its container ended.
func (s *installation) kill(ctx context.Context, name string) (end ending, err error) {
	watched, err := s.k.follow(ctx, "get", "pod", name, "--watch", "--output", "json")
	if err != nil {
		return end, err
	}
	defer watched.stop()
	logged, err := s.k.follow(ctx, "logs", "--follow", name)
	if err != nil {
		return end, err
	}
	defer logged.stop()
	// Both see the pod before it is deleted.
	err = waitFor(ctx, time.Minute, "the pod and its log are followed", func(context.Context) error {
		if watched.text() == "" || !strings.Contains(logged.text(), waiting) {
			return errors.New("not yet")
		}
		return nil
	})
	if err != nil {
		return end, err
	}
	// Not forced: a forced delete returns while the container still runs, and then it can take the released lock
	// and finish the upgrade. Without it the pod stays listed until the container is dead.
	if err = s.k.remove(ctx, []string{"pod/" + name}, "--grace-period=1"); err != nil {
		return end, err
	}
	err = waitFor(ctx, time.Minute, "the end of the container is seen", func(context.Context) (err error) {
		end, err = terminated(watched.text())
		return err
	})
	if err != nil {
		return end, err
	}
	return end, killedWhileWaiting(end, logged.text())
}

func (s *installation) interruptedUpgrade(ctx context.Context) (string, error) {
	if err := s.backup(ctx); err != nil {
		return "", err
	}
	before, err := s.running(ctx, s.tag)
	if err != nil {
		return "", err
	}
	release, err := s.db.hold(ctx)
	if err != nil {
		return "", err
	}
	// With a shared database the older server stops first, as in "Stop, change, start" of the guide: a rolling
	// update would leave it running, and the newer server waits for it. SQLite's pod is replaced, not rolled.
	_, alone := s.db.(*sqlite)
	if !alone {
		if err = s.stop(ctx); err != nil {
			return "", err
		}
	}
	s.tag = next
	if err = s.prerequisites(ctx); err != nil {
		return "", err
	}
	if !alone {
		if err = s.applyStopped(ctx); err != nil {
			return "", err
		}
		s.parameters["stopped"] = false
	}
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
	// The old settings file stays as long as the new pods are not healthy. A stopped installation counts as
	// healthy, so after a stop the file is gone already.
	if alone {
		if _, err = s.k.ns(ctx, "get", "configmap", before.settings); err != nil {
			return "", fmt.Errorf("the old settings file went before the new server was healthy: %w", err)
		}
	}
	// A server that said it waits and then ended by itself was not killed while it waited.
	var waits pod
	if err = s.k.get(ctx, &waits, "pod", victim); err != nil {
		return "", err
	}
	if c := waits.Status.ContainerStatuses; len(c) != 1 || c[0].State.Running == nil || c[0].RestartCount != 0 {
		return "", fmt.Errorf("the server that waited has ended or restarted: %s", waits.Status.Phase)
	}
	end, err := s.kill(ctx, victim)
	if err != nil {
		return "", err
	}
	if err = release(ctx); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	// The check of the guide after an upgrade.
	if _, err = s.k.ns(ctx, "rollout", "status", "deployment/shelly-manager", "--timeout=5m"); err != nil {
		return "", err
	}
	pods, err := s.serverPods(ctx)
	if err != nil {
		return "", err
	}
	finished, sealed := false, false
	for _, p := range pods {
		if p.Metadata.Name == victim {
			return "", fmt.Errorf("the killed pod %s is still there", victim)
		}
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
	return fmt.Sprintf("killed while it waited for the lock (exit code %d); a new pod finished step 4, and one encrypted", end.ExitCode),
		s.records(ctx, []string{installed}, nil)
}

// goBack follows "Go back" of docs/guides/kubernetes-upgrade-and-recovery.md.
func (s *installation) goBack(ctx context.Context) (string, error) {
	if err := s.record(ctx, upgraded); err != nil {
		return "", err
	}
	// All rows are there now; the one written after the upgrade may not be there at the end.
	if err := s.records(ctx, []string{installed, s.dumped, upgraded}, nil); err != nil {
		return "", err
	}
	how, err := s.db.stopAndRestore(ctx)
	if err != nil {
		return "", err
	}
	// The older tag first, still stopped: the newer server must not upgrade the restored database again.
	s.tag = previous
	if err = s.applyStopped(ctx); err != nil {
		return "", err
	}
	if err = s.start(ctx); err != nil {
		return "", err
	}
	there, gone := s.restored()
	return how + ", older tag running", s.records(ctx, there, gone)
}

// beforeBackup begins the name of the row that each backup gets of its own.
const beforeBackup = "before-backup-"

// backup writes a row and then backs up, so that the restore of an earlier backup shows.
func (s *installation) backup(ctx context.Context) error {
	s.backups++
	s.dumped = fmt.Sprintf("%s%d", beforeBackup, s.backups)
	if err := s.record(ctx, s.dumped); err != nil {
		return err
	}
	return s.db.backup(ctx)
}

// restored are the rows a restore of the last backup brings back, and the one it leaves out.
func (s *installation) restored() (there, gone []string) {
	return []string{installed, s.dumped}, []string{upgraded}
}

// leftBehind is what a removal should not have left. A created database stays, and with it the three Services
// that its operator keeps for it.
func leftBehind(names []string, created bool) []string {
	return slices.DeleteFunc(names, func(name string) bool {
		kept, found := strings.CutPrefix(name, "service/"+cluster+"-")
		return created && found && slices.Contains([]string{"r", "ro", "rw"}, kept)
	})
}

func (s *installation) removeAndInstall(ctx context.Context) (string, error) {
	three := []string{"ocirepository/shelly-manager", "kustomization/shelly-manager-install", "resourcesetinputprovider/shelly-manager"}
	if err := s.k.remove(ctx, three, "--wait", "--timeout=5m"); err != nil {
		return "", err
	}
	err := waitFor(ctx, 5*time.Minute, "the installation is gone", func(ctx context.Context) error {
		left, listErr := s.k.names(ctx, "deployments,resourcesets,kustomizations,ocirepositories,services")
		if listErr != nil {
			return listErr
		}
		_, created := s.db.(*cnpg)
		left = leftBehind(left, created)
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
	if err = s.db.stayed(ctx); err != nil {
		return "", err
	}
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	if _, err = s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	return "the data stayed, the record is there after the new installation", s.records(ctx, []string{installed}, nil)
}
