package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	subnet     = "10.59.0.0/24"
	registryIP = "10.59.0.200"
	// scanRange holds no address of the test: the server under test scans this and nothing else.
	scanRange = "10.59.0.248/29"
	// inCluster is the test registry as the nodes and the controllers reach it.
	inCluster = registryIP + ":5000"
)

// environment is what one run made, and must remove.
type environment struct {
	options
	name, repo, dir                      string
	kubeconfig, talosconfig, state, cert string
	registry                             string // the test registry as this computer reaches it
	log                                  io.WriteCloser
	kube                                 *kube

	cluster, builder bool
	volumes          []string
	newImages        []string // images this run added, by the name it used
}

func newEnvironment(ctx context.Context, o options) (*environment, error) {
	random := make([]byte, 3)
	if _, err := rand.Read(random); err != nil {
		return nil, err
	}
	e := &environment{options: o, name: "sm959-" + hex.EncodeToString(random)}
	dir := o.dir
	if dir == "" {
		temporary, err := os.MkdirTemp("", e.name+"-")
		if err != nil {
			return nil, err
		}
		dir = temporary
	}
	dir, err := filepath.Abs(filepath.Join(dir, e.name))
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	e.dir = dir
	e.kubeconfig = filepath.Join(dir, "kubeconfig")
	e.talosconfig = filepath.Join(dir, "talosconfig")
	e.state = filepath.Join(dir, "state")
	e.cert = filepath.Join(dir, "certs")
	// Every program of this run reads these two, so none falls back to a file of the user.
	if err = errors.Join(os.Setenv("KUBECONFIG", e.kubeconfig), os.Setenv("TALOSCONFIG", e.talosconfig)); err != nil {
		return nil, err
	}
	if e.log, err = os.Create(filepath.Join(dir, "run.log")); err != nil {
		return nil, err
	}
	root, err := e.execute(ctx, command{name: "git", args: []string{"rev-parse", "--show-toplevel"}, dir: "."})
	if err != nil {
		return nil, err
	}
	e.repo = strings.TrimSpace(root)
	return e, e.preflight(ctx)
}

// preflight changes nothing. It refuses a full disk and a test network that would hide a real one.
func (e *environment) preflight(ctx context.Context) error {
	dockerRoot, err := e.docker(ctx, "info", "--format", "{{.DockerRootDir}}")
	if err != nil {
		return err
	}
	for _, dir := range []string{e.dir, dockerRoot} {
		var fs syscall.Statfs_t
		if err = syscall.Statfs(dir, &fs); err != nil {
			return fmt.Errorf("free space of %s: %w", dir, err)
		}
		if free := fs.Bavail * uint64(fs.Bsize) >> 20; free < e.minFreeMiB { //nolint:gosec // a block size is positive
			return fmt.Errorf("%s has %d MiB free, the run needs %d", dir, free, e.minFreeMiB)
		}
	}
	used, err := e.usedNetworks(ctx)
	if err != nil {
		return err
	}
	return checkSubnet(netip.MustParsePrefix(subnet), used)
}

// usedNetworks lists what the routes and the Docker networks of this computer cover.
func (e *environment) usedNetworks(ctx context.Context) ([]netip.Prefix, error) {
	text, err := e.execute(ctx, command{name: "ip", args: []string{"-4", "-json", "route", "show", "table", "all"}})
	if err != nil {
		return nil, err
	}
	var routes []struct {
		Dst string `json:"dst"`
	}
	if err = json.Unmarshal([]byte(text), &routes); err != nil {
		return nil, fmt.Errorf("routes: %w", err)
	}
	var names []string
	for _, route := range routes {
		if route.Dst != "default" {
			names = append(names, route.Dst)
		}
	}
	ids, err := e.docker(ctx, "network", "ls", "--quiet")
	if err != nil {
		return nil, err
	}
	subnets, err := e.docker(ctx, append([]string{"network", "inspect", "--format", "{{range .IPAM.Config}}{{.Subnet}} {{end}}"}, strings.Fields(ids)...)...)
	if err != nil {
		return nil, err
	}
	names = append(names, strings.Fields(subnets)...)
	var used []netip.Prefix
	for _, name := range names {
		if !strings.Contains(name, "/") {
			name += "/32"
			if strings.Contains(name, ":") {
				continue // an IPv6 host route
			}
		}
		prefix, err := netip.ParsePrefix(name)
		if err != nil {
			return nil, fmt.Errorf("network %q: %w", name, err)
		}
		used = append(used, prefix)
	}
	return used, nil
}

// remember notes that an image was not there before the run uses its name, so that the removal takes it away.
func (e *environment) remember(ctx context.Context, image string) {
	if _, err := e.docker(ctx, "image", "inspect", "--format", "{{.Id}}", image); err != nil {
		e.newImages = append(e.newImages, image)
	}
}

// remove takes away what this run made, and then looks whether it is gone. What stays is reported.
func (e *environment) remove(ctx context.Context) error {
	var problems []error
	note := func(_ string, err error) {
		if err != nil {
			problems = append(problems, err)
		}
	}
	if e.cluster {
		note(e.docker(ctx, "rm", "--force", "--volumes", e.name+"-registry"))
		note(e.tool(ctx, talosctlTool, "talosctl", command{args: []string{
			"cluster", "destroy", "--name", e.name, "--state", e.state,
		}}))
	}
	if e.builder {
		note(e.docker(ctx, "buildx", "rm", e.name))
	}
	for _, image := range e.newImages {
		if _, err := e.docker(ctx, "image", "inspect", "--format", "{{.Id}}", image); err != nil {
			continue // never arrived
		}
		if _, err := e.docker(ctx, "image", "rm", image); err != nil {
			fmt.Printf("stays: image %s (%v)\n", image, err)
		}
	}
	for _, dir := range []string{"previous", "packages", "pulled", "certs", "state", "platform"} {
		problems = append(problems, os.RemoveAll(filepath.Join(e.dir, dir)))
	}

	for _, check := range [][]string{
		{"ps", "--all", "--quiet", "--filter", "name=" + e.name},
		{"network", "ls", "--quiet", "--filter", "name=" + e.name},
		{"volume", "ls", "--quiet", "--filter", "name=buildx_buildkit_" + e.name},
	} {
		left, err := e.docker(ctx, check...)
		if err != nil || left != "" {
			problems = append(problems, fmt.Errorf("left behind: docker %s: %q %w", strings.Join(check, " "), left, err))
		}
	}
	for _, volume := range e.volumes {
		if _, err := e.docker(ctx, "volume", "inspect", "--format", "{{.Name}}", volume); err == nil {
			problems = append(problems, fmt.Errorf("left behind: volume %s", volume))
		}
	}
	if err := errors.Join(problems...); err != nil {
		return fmt.Errorf("the removal was not complete: %w", err)
	}
	fmt.Println("removed: containers, network, volumes, builder and the images this run added")
	return nil
}

// recordVolumes notes the volumes of a container, to check after the removal that they are gone.
func (e *environment) recordVolumes(ctx context.Context, container string) error {
	names, err := e.docker(ctx, "inspect", "--format", `{{range .Mounts}}{{if eq .Type "volume"}}{{.Name}} {{end}}{{end}}`, container)
	e.volumes = append(e.volumes, strings.Fields(names)...)
	return err
}
