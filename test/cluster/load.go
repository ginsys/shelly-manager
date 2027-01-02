package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The load comes from several pods, because the server counts requests per client address: each pod stays below
// the limit of 1000 an hour (helper/main.go). Half of them keep their connections.
const loaders = 4

// totals is what one load pod says it sent.
type totals struct{ requests, failed, repeated int }

// loadLog reads what a load pod printed: its last totals, the first failures, and whether it sent all it may.
func loadLog(log string) (sent totals, failures []string, ranOut bool) {
	for _, line := range strings.Split(log, "\n") {
		var t totals
		if _, err := fmt.Sscanf(line, "totals requests=%d failed=%d repeated=%d", &t.requests, &t.failed, &t.repeated); err == nil {
			sent = t
		}
		if strings.HasPrefix(line, "failed: ") && len(failures) < 3 {
			failures = append(failures, line)
		}
		ranOut = ranOut || line == "stopped"
	}
	return sent, failures, ranOut
}

func loader(i int) string {
	mode := "keep"
	if i%2 == 1 {
		mode = "fresh"
	}
	return `apiVersion: v1
kind: Pod
metadata: {name: load-` + fmt.Sprint(i) + `, namespace: shelly-manager, labels: {app: load}}
spec:
  restartPolicy: Never
  securityContext: {runAsNonRoot: true, runAsUser: 10001, seccompProfile: {type: RuntimeDefault}}
  containers:
    - name: load
      image: ` + inCluster + `/helper:test
      args: ["load", "http://shelly-manager:8080", "` + mode + `", "` + installed + `"]
      env:
        - name: API_KEY
          valueFrom: {secretKeyRef: {name: ` + keysSecret + `, key: admin-api-key}}
      securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: ["ALL"]}}
`
}

// loadNow reads the load pods. A pod that sent all it may covers nothing any more, which is an error.
func (s *installation) loadNow(ctx context.Context) (each []totals, failures []string, err error) {
	for i := range loaders {
		log, logErr := s.k.ns(ctx, "logs", fmt.Sprintf("pod/load-%d", i))
		if logErr != nil {
			return nil, nil, logErr
		}
		sent, failed, ranOut := loadLog(log)
		if ranOut {
			return nil, nil, fmt.Errorf("load-%d sent all its %d requests before the end: %s", i, sent.requests, strings.Join(failed, "; "))
		}
		each, failures = append(each, sent), append(failures, failed...)
	}
	return each, failures, nil
}

// keepLogs follows the log of every server pod from when it appears, because a pod that answered a failed request
// can be gone when the proof ends. The returned function ends that and, if asked, writes the logs into the run's
// directory.
func (s *installation) keepLogs(ctx context.Context) (end func(write bool)) {
	ctx, cancel := context.WithCancel(ctx)
	logs := map[string]*followed{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			names, _ := s.k.names(ctx, "pods", "--selector", "app.kubernetes.io/name=shelly-manager")
			for _, name := range names {
				// A pod whose container had not started yet gave nothing and is followed again.
				if f := logs[name]; f == nil || f.text() == "" {
					if f != nil {
						f.stop()
					}
					if f, err := s.k.follow(ctx, "logs", "--follow", name); err == nil {
						logs[name] = f
					}
				}
			}
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}()
	return func(write bool) {
		cancel()
		<-done
		for name, f := range logs {
			f.stop()
			if !write {
				continue
			}
			path := filepath.Join(s.e.dir, "server-"+strings.TrimPrefix(name, "pod/")+".log")
			if err := os.WriteFile(path, []byte(f.text()), 0o600); err != nil {
				fmt.Println("server log not written:", err)
				continue
			}
			fmt.Println("server log:", path)
		}
	}
}

// underLoad runs a change while the load pods read and write, and fails where one request did.
func (s *installation) underLoad(ctx context.Context, change func(context.Context) (string, error)) (string, error) {
	started := time.Now()
	end, failed := s.keepLogs(ctx), true
	defer func() { end(failed) }()
	for i := range loaders {
		if err := s.k.apply(ctx, loader(i)); err != nil {
			return "", err
		}
	}
	// more waits until every pod sent ten requests more than it had at from.
	more := func(from []totals) error {
		return waitFor(ctx, 3*time.Minute, "every load pod sends", func(ctx context.Context) error {
			each, _, err := s.loadNow(ctx)
			if err != nil {
				return err
			}
			for i := range each {
				if each[i].requests < from[i].requests+10 {
					return fmt.Errorf("load-%d has sent %d requests", i, each[i].requests)
				}
			}
			return nil
		})
	}
	if err := more(make([]totals, loaders)); err != nil {
		return "", err
	}
	note, err := change(ctx)
	if err != nil {
		if _, failures, loadErr := s.loadNow(ctx); loadErr != nil || len(failures) > 0 {
			err = errors.Join(err, loadErr, fmt.Errorf("failed requests: %s", strings.Join(failures, "; ")))
		}
		return "", err
	}
	// The load goes on past the end of the change.
	at, _, err := s.loadNow(ctx)
	if err != nil {
		return "", err
	}
	if err = more(at); err != nil {
		return "", err
	}
	each, failures, err := s.loadNow(ctx)
	if err != nil {
		return "", err
	}
	var sum totals
	for _, t := range each {
		sum.requests, sum.failed, sum.repeated = sum.requests+t.requests, sum.failed+t.failed, sum.repeated+t.repeated
	}
	result := fmt.Sprintf("load of %d pods: %d requests in %s, %d failed, %d repeated by the client itself",
		loaders, sum.requests, time.Since(started).Round(time.Second), sum.failed, sum.repeated)
	if sum.failed > 0 {
		return "", fmt.Errorf("%s: %s", result, strings.Join(failures, "; "))
	}
	for i := range loaders {
		if err = s.k.remove(ctx, []string{fmt.Sprintf("pod/load-%d", i)}, "--grace-period=1"); err != nil {
			return "", err
		}
	}
	failed = false
	return note + "; " + result, nil
}

// upgrade follows "Upgrade" of docs/guides/kubernetes-upgrade-and-recovery.md.
func (s *installation) upgrade(ctx context.Context) (string, error) {
	s.tag = next
	if err := s.prerequisites(ctx); err != nil {
		return "", err
	}
	if err := s.applyObjects(ctx); err != nil {
		return "", err
	}
	got, err := s.waitRunning(ctx, s.tag)
	if err != nil {
		return "", err
	}
	// With fewer pods asked for, the ones that are ending would make up the number below.
	if got.want != s.replicas() {
		return "", fmt.Errorf("%d pods wanted after the upgrade, not %d", got.want, s.replicas())
	}
	if _, err = s.k.ns(ctx, "rollout", "status", "deployment/shelly-manager", "--timeout=5m"); err != nil {
		return "", err
	}
	// The old pods serve until they end.
	err = waitFor(ctx, 8*time.Minute, "the old pods are gone", func(ctx context.Context) error {
		list, listErr := s.k.pods(ctx)
		if listErr == nil && len(list) != s.replicas() {
			listErr = fmt.Errorf("%d pods", len(list))
		}
		return listErr
	})
	if err != nil {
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

func (s *installation) upgradeUnderLoad(ctx context.Context) (string, error) {
	if err := s.backup(ctx); err != nil {
		return "", err
	}
	return s.underLoad(ctx, s.upgrade)
}

func (s *installation) interruptedUnderLoad(ctx context.Context) (string, error) {
	return s.underLoad(ctx, s.interruptedUpgrade)
}

// scale asks for three pods.
func (s *installation) scale(ctx context.Context) (string, error) {
	s.parameters["replicas"] = 3
	if err := s.applyObjects(ctx); err != nil {
		return "", err
	}
	err := waitFor(ctx, 8*time.Minute, "three pods run", func(ctx context.Context) error {
		got, err := s.running(ctx, s.tag)
		if err == nil && got.want != 3 {
			err = fmt.Errorf("%d pods wanted", got.want)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	// A budget whose selector matches none of the pods protects nothing.
	err = waitFor(ctx, 3*time.Minute, "the PodDisruptionBudget counts the three pods", func(ctx context.Context) error {
		var budget struct {
			Status struct{ CurrentHealthy, DesiredHealthy int }
		}
		if getErr := s.k.get(ctx, &budget, "poddisruptionbudget", "shelly-manager"); getErr != nil {
			return getErr
		}
		if b := budget.Status; b.CurrentHealthy != 3 || b.DesiredHealthy != 1 {
			return fmt.Errorf("it counts %d healthy pods and keeps %d", b.CurrentHealthy, b.DesiredHealthy)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return "3 pods ready, the PodDisruptionBudget counts them and keeps 1", s.records(ctx, []string{installed}, nil)
}

// serverProofs are those of a database that several pods share. more come before the first upgrade.
func (s *installation) serverProofs(more ...proof) []proof {
	proofs := append([]proof{
		{"install", 15 * time.Minute, s.install},
		{"change a parameter", 10 * time.Minute, s.changeParameter},
		{"restart after a changed Secret", 10 * time.Minute, s.changedSecret},
		{"stop and start", 10 * time.Minute, s.stopAndStart},
	}, more...)
	return append(proofs,
		proof{"upgrade under load", 15 * time.Minute, s.upgradeUnderLoad},
		proof{"go back from a dump", 20 * time.Minute, s.goBack},
		proof{"interrupted upgrade under load", 20 * time.Minute, s.interruptedUnderLoad},
		proof{"go back again", 20 * time.Minute, s.goBack},
		proof{"scale to 3", 10 * time.Minute, s.scale},
		proof{"upgrade with 3 pods under load", 15 * time.Minute, s.upgradeUnderLoad},
		proof{"remove and install again", 15 * time.Minute, s.removeAndInstall},
	)
}
