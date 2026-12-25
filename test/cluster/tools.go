package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Every version a run uses. The programs come through "mise exec", so mise.toml does not list them.
const (
	talosctlTool = "talosctl@1.14.9"
	kubectlTool  = "kubectl@1.37.4"
	fluxTool     = "flux2@2.10.2"

	talosImage        = "ghcr.io/siderolabs/talos:v1.14.9"
	kubernetesVersion = "1.37.1"
	registryImage     = "registry:2.8.3"
	// v0.16.0, by digest: a pull by tag would move the tag on the developer's computer.
	buildkitImage = "moby/buildkit@sha256:bc1fe18224dbcb92599139db0c745696c48ba9fd4ac24038d1fa81fdd7dcac27"
	busyboxImage  = "docker.io/library/busybox:1.37.0"

	localPathURL    = "https://raw.githubusercontent.com/rancher/local-path-provisioner/v0.0.39/deploy/local-path-storage.yaml"
	localPathSum    = "6e588dc255fea9799e13e5d34336fbd84fe1d9a9700acf61c6dd6138cc754103"
	fluxOperatorURL = "https://github.com/controlplaneio-fluxcd/flux-operator/releases/download/v0.65.0/install.yaml"
	fluxOperatorSum = "91b4e9ea07ebc2f515938b85a9118db49ef955235d6ac08d89a51bd2067dd613"
	cnpgURL         = "https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v1.31.0/cnpg-1.31.0.yaml"
	cnpgSum         = "8c21ba315125dc9b32f7c7e91dd25afd417b13865d5d4b1fd924b3387a404520"

	// The external databases. The image of a created PostgreSQL is the one the package names, so the external one
	// is of the next major version and the two runs cover both.
	postgresServerImage = "docker.io/library/postgres:17.12@sha256:00bac32e99d4924150fa2a55aa5ae7ef0cea493b04f9484af55219ca20152a57"
	mysqlServerImage    = "docker.io/library/mysql:8.4.13@sha256:40cbe63f35f4ebcf8261d4bf3eceabce8a7d0043fef38b36315206a0c91a60ea"
)

// command is one program call. Its standard input is never logged: it can hold a key.
type command struct {
	name   string
	args   []string
	stdin  []byte
	env    []string
	dir    string
	secret bool // the input holds a key, which an error text can repeat: keep no standard error
}

// execute runs a program and returns its standard output. The call and what it wrote to standard error go to
// the run's log.
func (e *environment) execute(ctx context.Context, c command) (string, error) {
	cmd := exec.CommandContext(ctx, c.name, c.args...)
	cmd.Dir = c.dir
	if cmd.Dir == "" {
		cmd.Dir = e.repo
	}
	cmd.Env = append(os.Environ(), c.env...)
	cmd.Stdin = bytes.NewReader(c.stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 10 * time.Second
	_, _ = fmt.Fprintf(e.log, "%s + %s %s\n", time.Now().Format(time.TimeOnly), c.name, strings.Join(c.args, " "))
	err := cmd.Run()
	if c.secret {
		stderr.Reset()
	}
	_, _ = e.log.Write(stderr.Bytes())
	if err != nil {
		tail := strings.TrimSpace(stderr.String())
		if len(tail) > 1500 {
			tail = tail[len(tail)-1500:]
		}
		if ctx.Err() != nil {
			err = fmt.Errorf("%w (%w)", ctx.Err(), err)
		}
		return stdout.String(), fmt.Errorf("%s %s: %w: %s", c.name, strings.Join(c.args, " "), err, tail)
	}
	return stdout.String(), nil
}

func (e *environment) docker(ctx context.Context, args ...string) (string, error) {
	out, err := e.execute(ctx, command{name: "docker", args: args})
	return strings.TrimSpace(out), err
}

// pinned are the arguments of mise that run a pinned program on this run's files and daemon. A mise
// configuration can set these three itself, so "env" sets them after mise.
func (e *environment) pinned(tool, program string, args []string) []string {
	return append([]string{"exec", tool, "--", "env", "KUBECONFIG=" + e.kubeconfig, "TALOSCONFIG=" + e.talosconfig,
		"DOCKER_HOST=" + e.daemon, program}, args...)
}

// tool runs a pinned program through mise.
func (e *environment) tool(ctx context.Context, tool, program string, c command) (string, error) {
	c.name, c.args = "mise", e.pinned(tool, program, c.args)
	return e.execute(ctx, c)
}

// download fetches a manifest and refuses one that is not the pinned file.
func download(ctx context.Context, url, sum, dir string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return "", err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", url, response.Status)
	}
	if got := sha256.Sum256(body); hex.EncodeToString(got[:]) != sum {
		return "", fmt.Errorf("%s: the file is not the pinned one", url)
	}
	path := filepath.Join(dir, filepath.Base(url))
	return path, os.WriteFile(path, body, 0o600)
}

// waitFor asks check until it succeeds or the limit ends, and then reports what check said last.
func waitFor(ctx context.Context, limit time.Duration, what string, check func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var last error
	for {
		err := check(ctx)
		if err == nil {
			return nil
		}
		if ctx.Err() == nil || last == nil {
			last = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: not within %s: %w", what, limit, last)
		case <-time.After(2 * time.Second):
		}
	}
}
