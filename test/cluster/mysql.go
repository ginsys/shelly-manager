package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const mysqlHost = "mysql." + databaseNamespace + ".svc"

// mysql is an external MySQL.
type mysql struct {
	s        *installation
	password string
	// database is the one that the connection text names. A restore moves the installation to a new one.
	database string
}

// proofs adds one before the removal: the last upgrade is done, so only the current version runs.
func (d *mysql) proofs() []proof {
	proofs := d.s.serverProofs()
	return slices.Insert(proofs, len(proofs)-1, proof{"the documented connection text", 10 * time.Minute, d.documented})
}

func (d *mysql) rows() rows { return deviceRows }

// dsn is the connection text in the form that the server's documents show.
func (d *mysql) dsn() string {
	return "shelly:" + d.password + "@tcp(" + mysqlHost + ":3306)/" + d.database
}

// secretDSN writes the Secret that the installation reads the connection text from.
func (d *mysql) secretDSN(ctx context.Context, dsn string) error {
	return d.s.secret(ctx, namespace, "database-dsn", map[string][]byte{"dsn": []byte(dsn)})
}

// documented takes parseTime out of the connection text again, which only the previous version needs.
func (d *mysql) documented(ctx context.Context) (string, error) {
	s := d.s
	if err := d.secretDSN(ctx, d.dsn()); err != nil {
		return "", err
	}
	if err := s.restart(ctx); err != nil {
		return "", err
	}
	if err := s.record(ctx, documentedRow); err != nil {
		return "", err
	}
	return "restarted without parseTime, earlier records read and a new one written",
		s.records(ctx, []string{installed, documentedRow}, nil)
}

func (d *mysql) parameters() map[string]any {
	return map[string]any{"database": map[string]any{"type": "mysql", "dsnSecret": "database-dsn"}}
}

func (d *mysql) prepare(ctx context.Context) error {
	s := d.s
	var err error
	d.database = "shelly"
	if d.password, err = newKey(); err != nil {
		return err
	}
	root, err := newKey()
	if err != nil {
		return err
	}
	if _, err = s.k.ctl(ctx, "create", "namespace", databaseNamespace); err != nil {
		return err
	}
	// The previous version adds no parseTime of its own and cannot read a time column without it.
	if err = errors.Join(
		s.secret(ctx, databaseNamespace, "mysql", map[string][]byte{"password": []byte(d.password), "root": []byte(root)}),
		d.secretDSN(ctx, d.dsn()+"?parseTime=true"),
	); err != nil {
		return err
	}
	// The server that only initialises does not listen on the network, so it is not ready over TCP.
	return s.databaseServer(ctx, "mysql", 3306, `  containers:
    - name: mysql
      image: `+mysqlServerImage+`
      env:
        - {name: MYSQL_DATABASE, value: shelly}
        - {name: MYSQL_USER, value: shelly}
        - {name: MYSQL_PASSWORD, valueFrom: {secretKeyRef: {name: mysql, key: password}}}
        - {name: MYSQL_ROOT_PASSWORD, valueFrom: {secretKeyRef: {name: mysql, key: root}}}
      readinessProbe: {exec: {command: ["mysqladmin", "ping", "--protocol=TCP", "-h", "127.0.0.1"]}, periodSeconds: 3}
`)
}

// client runs one command of the guide in the database pod, connected over the network. The password is in the
// environment, because nobody can answer the prompt of -p.
func (d *mysql) client(ctx context.Context, line string) (string, error) {
	return d.s.databaseCtl(ctx, "exec", "mysql", "--", "sh", "-c", `export MYSQL_PWD="$MYSQL_PASSWORD"; cd /tmp; `+line)
}

// The options of the guide's commands, with the values of the installation.
const mysqlOptions = " --protocol=TCP --ssl-mode=PREFERRED -h '" + mysqlHost + "' -P 3306 -u 'shelly'"

func (d *mysql) backup(ctx context.Context) error {
	_, err := d.client(ctx, "mysqldump"+mysqlOptions+
		" --single-transaction --no-tablespaces --set-gtid-purged=OFF '"+d.database+"' > shelly.sql")
	return err
}

func (d *mysql) stopAndRestore(ctx context.Context) (string, error) {
	if err := d.s.stop(ctx); err != nil {
		return "", err
	}
	restored := d.database + "_new"
	// The second line is the administrator's step of the guide: root makes the database and grants it.
	for _, line := range []string{
		"tail -n 1 shelly.sql | grep '^-- Dump completed'",
		`MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql --protocol=TCP -h '` + mysqlHost + "' -u root -e 'CREATE DATABASE `" +
			restored + "`; GRANT ALL PRIVILEGES ON `" + restored + "`.* TO \"shelly\"@\"%\"'",
		"mysql" + mysqlOptions + " -e 'SHOW GRANTS'",
		"mysql" + mysqlOptions + " '" + restored + "' < shelly.sql",
	} {
		if _, err := d.client(ctx, line); err != nil {
			return "", err
		}
	}
	d.database = restored
	// The previous version runs next, so the connection text keeps parseTime.
	if err := d.secretDSN(ctx, d.dsn()+"?parseTime=true"); err != nil {
		return "", err
	}
	return "restored the dump with the guide's commands for MySQL, into " + restored, nil
}

// hold locks the step record for writing, so that the record of step 4 cannot be written.
func (d *mysql) hold(ctx context.Context) (func(context.Context) error, error) {
	// The statement that sleeps runs after the one that locks, in the same session.
	const sleeping = "SELECT ID FROM information_schema.processlist WHERE INFO = 'SELECT SLEEP(1800)'"
	sql := func(ctx context.Context, statement string) (string, error) {
		out, err := d.client(ctx, `mysql -u shelly -N -B `+d.database+` -e "`+statement+`"`)
		return strings.TrimSpace(out), err
	}
	_, err := d.client(ctx, "nohup mysql -u shelly "+d.database+
		" -e 'LOCK TABLES schema_steps READ; SELECT SLEEP(1800)' >hold.log 2>&1 &")
	if err != nil {
		return nil, err
	}
	var holder string
	taken := waitFor(ctx, time.Minute, "the lock is held", func(ctx context.Context) error {
		out, err := sql(ctx, sleeping)
		if holder = out; err == nil && (holder == "" || strings.Contains(holder, "\n")) {
			err = fmt.Errorf("sessions that hold it: %q", out)
		}
		return err
	})
	return func(ctx context.Context) error {
		out, err := sql(ctx, sleeping)
		if err == nil && out != holder {
			err = fmt.Errorf("the lock was not held to the end: %q", out)
		}
		if err != nil {
			return err
		}
		_, err = sql(ctx, "KILL "+holder)
		return err
	}, taken
}

// stayed has nothing to look at: the package never made this database.
func (d *mysql) stayed(context.Context) error { return nil }
