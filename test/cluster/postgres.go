package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// An external database is one pod in a namespace of its own. Its client commands run in that pod.
const (
	databaseNamespace = "database"
	postgresHost      = "postgres." + databaseNamespace + ".svc"
	cluster           = "shelly-manager-db"
)

// database runs kubectl in the namespace of the external database.
func (s *installation) databaseCtl(ctx context.Context, args ...string) (string, error) {
	return s.k.ctl(ctx, append([]string{"--namespace", databaseNamespace}, args...)...)
}

// secret applies a Secret. Its values reach kubectl on its standard input and are never logged.
func (s *installation) secret(ctx context.Context, ns, name string, values map[string][]byte) error {
	manifest := "apiVersion: v1\nkind: Secret\nmetadata: {name: " + name + ", namespace: " + ns + "}\ndata:\n"
	for key, value := range values {
		manifest += "  " + key + ": " + base64.StdEncoding.EncodeToString(value) + "\n"
	}
	_, err := s.k.hidden(ctx, []byte(manifest), "apply", "--filename", "-")
	return err
}

// databaseServer creates the pod and the Service of an external database, and waits until it answers.
func (s *installation) databaseServer(ctx context.Context, name string, port int, pod string) error {
	manifest := fmt.Sprintf(`apiVersion: v1
kind: Service
metadata: {name: %[1]s, namespace: %[2]s}
spec:
  selector: {app: %[1]s}
  ports: [{port: %[3]d}]
---
apiVersion: v1
kind: Pod
metadata: {name: %[1]s, namespace: %[2]s, labels: {app: %[1]s}}
spec:
`, name, databaseNamespace, port) + pod
	if _, err := s.k.run(ctx, []byte(manifest), "apply", "--filename", "-"); err != nil {
		return err
	}
	_, err := s.databaseCtl(ctx, "wait", "--for=condition=Ready", "pod/"+name, "--timeout=8m")
	return err
}

// holdPostgres keeps a lock on the step record, so that the record of step 4 cannot be written. psql runs one
// command of psql in the pod that holds the database.
func holdPostgres(ctx context.Context, psql func(ctx context.Context, sql string) (string, error),
	background func(ctx context.Context) error) (func(context.Context) error, error) {
	const held = "FROM pg_locks WHERE relation = 'schema_steps'::regclass AND mode = 'ShareLock' AND granted"
	if err := background(ctx); err != nil {
		return nil, err
	}
	taken := waitFor(ctx, time.Minute, "the lock is held", func(ctx context.Context) error {
		out, err := psql(ctx, "SELECT count(*) "+held)
		if err == nil && strings.TrimSpace(out) != "1" {
			err = fmt.Errorf("%s locks", strings.TrimSpace(out))
		}
		return err
	})
	return func(ctx context.Context) error {
		out, err := psql(ctx, "SELECT pg_terminate_backend(pid) "+held)
		if err == nil && strings.TrimSpace(out) != "t" {
			err = fmt.Errorf("the lock was not held to the end: %q", out)
		}
		return err
	}, taken
}

// lockSteps is the shell command that takes the lock and keeps it, after the shell has ended.
func lockSteps(user, database string) string {
	// Process 1 of the container, in the postgres image PostgreSQL itself, adopts what the shell leaves behind, and
	// restarts the database where such a process ends with psql's code 2 for a lost connection. So a second shell
	// waits for psql and ends with 0. No file takes the output: a CloudNativePG pod can write almost nowhere.
	return "nohup sh -c \"psql -v ON_ERROR_STOP=1 -U " + user + " -d " + database +
		` -c 'BEGIN' -c 'LOCK TABLE schema_steps IN SHARE MODE' -c 'SELECT pg_sleep(1800)'; exit 0" >/dev/null 2>&1 &`
}

// postgres is an external PostgreSQL, checked with the certificate of the run's CA.
type postgres struct{ s *installation }

func (d *postgres) proofs() []proof { return d.s.serverProofs() }

func (d *postgres) rows() rows { return deviceRows }

func (d *postgres) parameters() map[string]any {
	return map[string]any{
		"database":       map[string]any{"type": "postgresql", "host": postgresHost, "passwordSecret": "database-password"},
		"caBundleSecret": "database-ca",
	}
}

func (d *postgres) prepare(ctx context.Context) error {
	s := d.s
	password, err := newKey()
	if err != nil {
		return err
	}
	certificate, key, err := s.e.ca.issue("postgres", []string{postgresHost}, nil)
	if err != nil {
		return err
	}
	if _, err = s.k.ctl(ctx, "create", "namespace", databaseNamespace); err != nil {
		return err
	}
	if err = errors.Join(
		s.secret(ctx, databaseNamespace, "postgres", map[string][]byte{
			"password": []byte(password), "tls.crt": certificate, "tls.key": key, "ca.crt": s.e.ca.pem,
		}),
		s.secret(ctx, namespace, "database-password", map[string][]byte{"password": []byte(password)}),
		s.secret(ctx, namespace, "database-ca", map[string][]byte{"ca.crt": s.e.ca.pem}),
	); err != nil {
		return err
	}
	// The key is readable by the group the server runs in and by nobody else, which PostgreSQL accepts.
	return s.databaseServer(ctx, "postgres", 5432, `  securityContext: {fsGroup: 999}
  containers:
    - name: postgres
      image: `+postgresServerImage+`
      args: ["-c", "ssl=on", "-c", "ssl_cert_file=/tls/tls.crt", "-c", "ssl_key_file=/tls/tls.key"]
      env:
        - {name: POSTGRES_USER, value: shelly}
        - {name: POSTGRES_DB, value: shelly}
        - {name: POSTGRES_PASSWORD, valueFrom: {secretKeyRef: {name: postgres, key: password}}}
      readinessProbe: {exec: {command: ["pg_isready", "-h", "127.0.0.1", "-U", "shelly"]}, periodSeconds: 3}
      volumeMounts: [{name: tls, mountPath: /tls, readOnly: true}]
  volumes:
    - name: tls
      secret: {secretName: postgres, defaultMode: 0440}
`)
}

// client runs one command of the guide in the database pod, connected as the installation connects: over the
// network with its certificate checked. The password answers the prompt of the client.
func (d *postgres) client(ctx context.Context, line string) (string, error) {
	return d.s.databaseCtl(ctx, "exec", "postgres", "--", "sh", "-c",
		`export PGSSLMODE=verify-full PGSSLROOTCERT=/tls/ca.crt PGPASSWORD="$POSTGRES_PASSWORD"; cd /tmp; `+line)
}

// The options of the guide's commands, with the values of the installation.
const external = " -h '" + postgresHost + "' -p 5432 -U 'shelly'"

func (d *postgres) backup(ctx context.Context) error {
	_, err := d.client(ctx, "pg_dump -Fc"+external+" -d 'shelly' -f shelly.dump")
	return err
}

// The guide's swap of the names: the loaded database takes the place of the old one, in both or in neither.
const swapNames = `ALTER DATABASE "shelly" RENAME TO "shelly_old"; ALTER DATABASE "shelly_new" RENAME TO "shelly"`

func (d *postgres) stopAndRestore(ctx context.Context) (string, error) {
	if err := d.s.stop(ctx); err != nil {
		return "", err
	}
	return d.restore(ctx)
}

// restore loads the dump into a new database and swaps the names, with the guide's commands. The old database is
// removed at once, so that a second restore finds neither name taken.
func (d *postgres) restore(ctx context.Context) (string, error) {
	for _, line := range []string{
		"createdb" + external + " -O 'shelly' 'shelly_new'",
		"pg_restore --exit-on-error" + external + " -d 'shelly_new' shelly.dump",
		"psql" + external + " -d postgres -v ON_ERROR_STOP=1 -c '" + swapNames + "'",
		"dropdb" + external + " 'shelly_old'",
	} {
		if _, err := d.client(ctx, line); err != nil {
			return "", err
		}
	}
	return "restored the dump with the guide's commands for an external PostgreSQL", nil
}

func (d *postgres) hold(ctx context.Context) (func(context.Context) error, error) {
	return holdPostgres(ctx, func(ctx context.Context, sql string) (string, error) {
		return d.s.databaseCtl(ctx, "exec", "postgres", "--", "psql", "-U", "shelly", "-d", "shelly", "-tAc", sql)
	}, func(ctx context.Context) error {
		_, err := d.s.databaseCtl(ctx, "exec", "postgres", "--", "sh", "-c", lockSteps("shelly", "shelly"))
		return err
	})
}

// stayed has nothing to look at: the package never made this database.
func (d *postgres) stayed(context.Context) error { return nil }

// cnpg is a PostgreSQL that the installation creates, with the CloudNativePG operator.
type cnpg struct{ s *installation }

func (d *cnpg) proofs() []proof {
	return d.s.serverProofs(proof{"an edit of the Cluster object stays", 10 * time.Minute, d.editStays})
}

func (d *cnpg) rows() rows { return deviceRows }

func (d *cnpg) parameters() map[string]any {
	return map[string]any{"database": map[string]any{"type": "postgresql", "provisioning": "in-cluster"}}
}

// prepare installs the operator, which the guide asks an administrator to have.
func (d *cnpg) prepare(ctx context.Context) error {
	s := d.s
	manifest, err := download(ctx, cnpgURL, cnpgSum, s.e.dir)
	if err != nil {
		return err
	}
	if _, err = s.k.ctl(ctx, "apply", "--server-side", "--filename", manifest); err != nil {
		return err
	}
	_, err = s.k.ctl(ctx, "wait", "--for=condition=Available", "--timeout=8m", "--namespace", "cnpg-system",
		"deployment/cnpg-controller-manager")
	return err
}

// primary is the guide's command that finds the primary pod.
func (d *cnpg) primary(ctx context.Context) (string, error) {
	names, err := d.s.k.names(ctx, "pods", "-l", "cnpg.io/cluster="+cluster+",cnpg.io/instanceRole=primary")
	if err == nil && len(names) != 1 {
		err = fmt.Errorf("expected one primary pod, not %d", len(names))
	}
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(names[0], "pod/"), nil
}

// exec runs one command in the primary pod, with stdin where the guide redirects a file into it.
func (d *cnpg) exec(ctx context.Context, stdin []byte, command ...string) (string, error) {
	pod, err := d.primary(ctx)
	if err != nil {
		return "", err
	}
	args := []string{"--namespace", namespace, "exec"}
	if stdin != nil {
		args = append(args, "-i")
	}
	return d.s.k.run(ctx, stdin, append(append(args, pod, "-c", "postgres", "--"), command...)...)
}

func (d *cnpg) dump() string { return filepath.Join(d.s.e.dir, "shelly.dump") }

func (d *cnpg) backup(ctx context.Context) error {
	dump, err := d.exec(ctx, nil, "pg_dump", "-Fc", "-d", "shelly")
	if err != nil {
		return err
	}
	return os.WriteFile(d.dump(), []byte(dump), 0o600)
}

func (d *cnpg) stopAndRestore(ctx context.Context) (string, error) {
	dump, err := os.ReadFile(d.dump())
	if err != nil {
		return "", err
	}
	if err = d.s.stop(ctx); err != nil {
		return "", err
	}
	// The guide's commands, while CloudNativePG runs: load into a new database, then swap the names.
	for _, step := range []struct {
		stdin   []byte
		command []string
	}{
		{nil, []string{"createdb", "-O", "shelly", "shelly_new"}},
		{dump, []string{"pg_restore", "--exit-on-error", "-d", "shelly_new"}},
		{nil, []string{"psql", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c",
			"ALTER DATABASE shelly RENAME TO shelly_old; ALTER DATABASE shelly_new RENAME TO shelly"}},
		{nil, []string{"dropdb", "shelly_old"}},
	} {
		if _, err = d.exec(ctx, step.stdin, step.command...); err != nil {
			return "", err
		}
	}
	return "restored the dump with the guide's commands for a created PostgreSQL", nil
}

func (d *cnpg) hold(ctx context.Context) (func(context.Context) error, error) {
	return holdPostgres(ctx, func(ctx context.Context, sql string) (string, error) {
		return d.exec(ctx, nil, "psql", "-d", "shelly", "-tAc", sql)
	}, func(ctx context.Context) error {
		_, err := d.exec(ctx, nil, "sh", "-c", lockSteps("postgres", "shelly"))
		return err
	})
}

func (d *cnpg) stayed(ctx context.Context) error {
	if _, err := d.s.k.ns(ctx, "get", "clusters.postgresql.cnpg.io", cluster); err != nil {
		return fmt.Errorf("the database did not stay: %w", err)
	}
	return nil
}

// instances reports an error until the Cluster asks for this many instances and has them ready.
func (d *cnpg) instances(ctx context.Context, want int) error {
	var got struct {
		Spec   struct{ Instances int }
		Status struct{ ReadyInstances int }
	}
	if err := d.s.k.get(ctx, &got, "clusters.postgresql.cnpg.io", cluster); err != nil {
		return err
	}
	if got.Spec.Instances != want || got.Status.ReadyInstances != want {
		return fmt.Errorf("the Cluster asks for %d instances and has %d ready, not %d", got.Spec.Instances, got.Status.ReadyInstances, want)
	}
	return nil
}

// editStays edits a field that the package sets when it creates the Cluster, changes a parameter and lets Flux
// apply everything again.
func (d *cnpg) editStays(ctx context.Context) (string, error) {
	s := d.s
	if _, err := s.k.ns(ctx, "patch", "clusters.postgresql.cnpg.io", cluster, "--type=merge", "--patch", `{"spec":{"instances":2}}`); err != nil {
		return "", err
	}
	err := waitFor(ctx, 5*time.Minute, "two instances are ready", func(ctx context.Context) error { return d.instances(ctx, 2) })
	if err != nil {
		return "", err
	}
	before, err := s.running(ctx, s.tag)
	if err != nil {
		return "", err
	}
	s.parameters["settings"] = map[string]any{"logging": map[string]any{"level": "info"}}
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	err = waitFor(ctx, 8*time.Minute, "pods with the changed parameter", func(ctx context.Context) error {
		got, runErr := s.running(ctx, s.tag)
		if runErr == nil && got.settings == before.settings {
			runErr = fmt.Errorf("still %s", got.settings)
		}
		return runErr
	})
	if err != nil {
		return "", err
	}
	if err = s.reconcile(ctx, "kustomization/shelly-manager-database"); err != nil {
		return "", err
	}
	// Flux notes the request also where applying failed, and then the edit stays for the wrong reason.
	err = waitFor(ctx, 3*time.Minute, "the database part is applied", func(ctx context.Context) error {
		return s.k.readyCondition(ctx, "kustomization", "shelly-manager-database")
	})
	if err != nil {
		return "", err
	}
	return "2 instances still there after a parameter change and a reconcile", d.instances(ctx, 2)
}
