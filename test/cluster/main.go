// Command cluster tests the Kubernetes deployment in deploy/kubernetes on a Talos cluster in Docker that it
// creates and removes itself. It never uses a cluster that was there before. docs/testing/CLUSTER_TEST.md
// says how to run it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// databases are the values of --db.
var databases = map[string]func(*installation) database{
	"sqlite":   func(s *installation) database { return &sqlite{s: s} },
	"postgres": func(s *installation) database { return &postgres{s: s} },
	"cnpg":     func(s *installation) database { return &cnpg{s: s} },
	"mysql":    func(s *installation) database { return &mysql{s: s} },
}

type options struct {
	route      string
	database   string
	dir        string
	keep       bool
	limit      time.Duration
	minFreeMiB uint64
}

// proof is one promise of the design, checked on the running cluster.
type proof struct {
	name  string
	limit time.Duration
	run   func(context.Context) (note string, err error)
}

func main() {
	var o options
	flag.StringVar(&o.route, "route", "flux", "how to install: flux, or kubectl as docs/guides/kubernetes-without-flux.md says (sqlite or postgres)")
	flag.StringVar(&o.database, "db", "sqlite", "database to test: sqlite, postgres (external), cnpg (PostgreSQL that the installation creates) or mysql")
	flag.StringVar(&o.dir, "dir", "", "directory for this run's files (default: a new temporary directory)")
	flag.BoolVar(&o.keep, "keep", false, "leave the cluster running when the run ends")
	flag.DurationVar(&o.limit, "limit", time.Hour, "time limit of setup and proofs; diagnosis and removal then have up to 13 minutes")
	flag.Uint64Var(&o.minFreeMiB, "min-free-mib", 15000, "start no run with less free space")
	flag.Parse()
	if databases[o.database] == nil {
		fmt.Fprintln(os.Stderr, "--db: sqlite, postgres, cnpg or mysql")
		os.Exit(2)
	}
	if err := checkRoute(o); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
}

func run(o options) (err error) {
	signalled, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalled, o.limit)
	defer cancel()

	e, err := newEnvironment(ctx, o)
	if err != nil {
		return err
	}
	// The removal has its own time limit: it runs after a failure, a time limit and a signal too.
	defer func() {
		if o.keep {
			fmt.Printf("kept: cluster %s, its kubeconfig is %s\n", e.name, e.kubeconfig)
			return
		}
		removal, done := context.WithTimeout(context.Background(), 10*time.Minute)
		defer done()
		err = errors.Join(err, e.remove(removal))
	}()

	s := &installation{e: e}
	s.db = databases[o.database](s)
	proofs := append(e.setupSteps(), s.db.proofs()...)
	if o.route == "kubectl" {
		proofs = s.kubectlProofs()
	}
	for i, p := range proofs {
		started := time.Now()
		step, done := context.WithTimeout(ctx, p.limit)
		note, err := p.run(step)
		done()
		took := time.Since(started).Round(time.Second)
		if err != nil {
			fmt.Printf("FAIL %s (%s): %v\n", p.name, took, err)
			for _, rest := range proofs[i+1:] {
				fmt.Printf("NOT RUN %s\n", rest.name)
			}
			e.diagnose()
			return fmt.Errorf("%s failed", p.name)
		}
		if note != "" {
			note = ": " + note
		}
		fmt.Printf("PASS %s (%s)%s\n", p.name, took, note)
	}
	return nil
}
