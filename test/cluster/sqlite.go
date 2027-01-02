package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const claim = "shelly-manager-data"

// sqlite is the database of an installation that names none: one file on a volume, one server pod.
type sqlite struct {
	s      *installation
	copied string // the file name of the last backup
	moved  int    // how often a database was moved aside
}

// jobCommand is what restore-job.yaml runs, up to its environment.
var jobCommand = regexp.MustCompile(`(?s)command: \["/app/shelly-manager"\].*?\n          env:`)

// asideCommand is what the test has the Job run to go back: the upgraded database moves aside first, so the
// restore finds none and leaves a backup from before encryption as it is. The test's older server has no restore
// of its own, so the newer image runs it here.
func asideCommand(file, folder string) string {
	return `command: ["sh", "-c"]
          args:
            - f="/data/exports/data/backups/` + file + `"; ls "$f" && mkdir ` + folder + ` &&
              mv /data/shelly.db* ` + folder + `/ &&
              /app/shelly-manager restore --config=/app/configs/shelly-manager.yaml "$f"
          env:`
}

func (d *sqlite) proofs() []proof {
	s := d.s
	return []proof{
		{"install", 15 * time.Minute, s.install},
		{"change a parameter", 10 * time.Minute, s.changeParameter},
		{"refused parameter", 5 * time.Minute, d.refusedParameter},
		{"restart after a changed Secret", 10 * time.Minute, s.changedSecret},
		{"stop and start", 10 * time.Minute, s.stopAndStart},
		{"refused upgrade", 10 * time.Minute, d.refusedUpgrade},
		{"interrupted upgrade", 20 * time.Minute, s.interruptedUpgrade},
		{"restore with the Job as shipped", 20 * time.Minute, d.shippedRestore},
		{"go back from a backup", 20 * time.Minute, s.goBack},
		{"remove and install again", 15 * time.Minute, s.removeAndInstall},
		// Last: it turns on TLS in the pod, and the proofs before it call the server over HTTP.
		{"the Wi-Fi agent's pod", 15 * time.Minute, s.agent},
	}
}

func (d *sqlite) rows() rows { return templateRows }

func (d *sqlite) parameters() map[string]any { return nil }

func (d *sqlite) prepare(context.Context) error { return nil }

// The refusals are checked with SQLite only: the package refuses before it reaches a database.
func (d *sqlite) refusedParameter(ctx context.Context) (string, error) {
	s := d.s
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

func (d *sqlite) refusedUpgrade(ctx context.Context) (string, error) {
	s := d.s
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

// backup makes a backup the way the Backups page does, and downloads it.
func (d *sqlite) backup(ctx context.Context) error {
	s := d.s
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
	d.copied = filepath.Base(params["filename"])
	return os.WriteFile(filepath.Join(s.e.dir, d.copied), file, 0o600)
}

// hold keeps SQLite's write lock from a pod of its own on the server's volume.
func (d *sqlite) hold(ctx context.Context) (func(context.Context) error, error) {
	s := d.s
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
		return nil, err
	}
	err = waitFor(ctx, 3*time.Minute, "the lock is held", func(ctx context.Context) error {
		log, logErr := s.k.ns(ctx, "logs", "pod/hold")
		if logErr == nil && !strings.Contains(log, "holding") {
			logErr = errors.New("not yet")
		}
		return logErr
	})
	return func(ctx context.Context) error { return s.k.remove(ctx, []string{"pod/hold"}) }, err
}

// restore puts one backup file back with restore-job.yaml on the volume. With aside, the Job first moves the
// upgraded database away; without it the Job runs as the package holds it.
func (d *sqlite) restore(ctx context.Context, packageDir, file string, aside bool) error {
	s := d.s
	path := filepath.Join(packageDir, "restore-job.yaml")
	job, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	// The change the guide asks for: the file name. The package already names the image of the test registry.
	manifest := strings.Replace(string(job), "/BACKUP-FILE-NAME", "/"+file, 1)
	if !strings.Contains(manifest, "image: "+serverImage(inCluster, s.tag)) || !strings.Contains(manifest, "/"+file) {
		return errors.New("restore-job.yaml does not have the image of the version or the file name")
	}
	if aside {
		if !jobCommand.MatchString(manifest) {
			return errors.New("restore-job.yaml does not have the command the test replaces")
		}
		d.moved++
		manifest = jobCommand.ReplaceAllLiteralString(manifest, asideCommand(file, fmt.Sprintf("/data/upgraded-%d", d.moved)))
	}
	// The release folder keeps its file as it came: a later restore reads it again.
	path = filepath.Join(s.e.dir, "restore-job.yaml")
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

// The backup first goes onto the volume with "kubectl cp", as for one that is only on your machine.
func (d *sqlite) stopAndRestore(ctx context.Context) (string, error) {
	s := d.s
	onVolume := "copied-" + d.copied
	pods, err := s.k.pods(ctx)
	if err != nil || len(pods) != 1 {
		return "", fmt.Errorf("expected one server pod: %d %w", len(pods), err)
	}
	if _, err = s.k.ns(ctx, "cp", filepath.Join(s.e.dir, d.copied), pods[0].Metadata.Name+":/data/exports/data/backups/"+onVolume); err != nil {
		return "", err
	}
	dir, err := s.e.pull(ctx, s.tag)
	if err != nil {
		return "", err
	}
	if err = s.stop(ctx); err != nil {
		return "", err
	}
	return "restored " + d.copied + " with restore-job.yaml", d.restore(ctx, dir, onVolume, true)
}

// shippedRestore runs restore-job.yaml as the package holds it, over the encrypted database. The restore gives the
// backup from before encryption this server's key itself, so the server started on it finds nothing to encrypt.
func (d *sqlite) shippedRestore(ctx context.Context) (string, error) {
	s := d.s
	dir, err := s.e.pull(ctx, s.tag)
	if err != nil {
		return "", err
	}
	if err = s.record(ctx, upgraded); err != nil {
		return "", err
	}
	if err = s.stop(ctx); err != nil {
		return "", err
	}
	if err = d.restore(ctx, dir, d.copied, false); err != nil {
		return "", err
	}
	if err = s.start(ctx); err != nil {
		return "", err
	}
	pods, err := s.serverPods(ctx)
	if err != nil || len(pods) != 1 {
		return "", fmt.Errorf("expected one server pod: %d %w", len(pods), err)
	}
	log, err := s.k.ns(ctx, "logs", pods[0].Metadata.Name)
	if err == nil && strings.Contains(log, encrypted) {
		err = errors.New("the server encrypted at its start: the restore left the backup readable")
	}
	if err != nil {
		return "", err
	}
	there, gone := s.restored()
	return "restored " + d.copied + " with the Job as shipped, nothing left to encrypt", s.records(ctx, there, gone)
}

func (d *sqlite) stayed(ctx context.Context) error {
	if _, err := d.s.k.ns(ctx, "get", "pvc", claim); err != nil {
		return fmt.Errorf("the volume did not stay: %w", err)
	}
	return nil
}
