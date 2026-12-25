package main

import (
	"cmp"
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
	"slices"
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
	daemon                               string // the Docker daemon the preflight checked
	log                                  io.WriteCloser
	kube                                 *kube
	ca                                   *authority

	cluster, builder bool
	volumes          []string
	newImages        []string // images this run added, by the name it used
	byDigest         []string // ids of images of their repositories that were here by digest only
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
	// The run's own directory is new: the removal deletes parts of it.
	if err = errors.Join(os.MkdirAll(filepath.Dir(dir), 0o700), os.Mkdir(dir, 0o700)); err != nil {
		return nil, err
	}
	fmt.Printf("run %s, files in %s\n", e.name, dir)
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

// named reports an error if Docker holds anything under the name of this run.
func (e *environment) named(ctx context.Context) error {
	var problems []error
	for _, check := range [][]string{
		{"ps", "--all", "--quiet", "--filter", "name=" + e.name},
		// talosctl removes by this label, whatever the container is called.
		{"ps", "--all", "--quiet", "--filter", "label=talos.cluster.name=" + e.name},
		{"network", "ls", "--quiet", "--filter", "name=" + e.name},
		{"network", "ls", "--quiet", "--filter", "label=talos.cluster.name=" + e.name},
		{"volume", "ls", "--quiet", "--filter", "name=" + e.name},
	} {
		found, err := e.docker(ctx, check...)
		if err == nil && found != "" {
			err = fmt.Errorf("docker %s: %q", strings.Join(check, " "), found)
		}
		problems = append(problems, err)
	}
	builders, err := e.docker(ctx, "buildx", "ls", "--format", "{{.Name}}")
	if err == nil && slices.Contains(strings.Fields(builders), e.name) {
		err = fmt.Errorf("a builder %s is there", e.name)
	}
	return errors.Join(append(problems, err)...)
}

// preflight changes nothing. It refuses a full disk and a test network that would hide a real one. It also
// refuses a name that is taken, so that everything under it at the end is of this run.
func (e *environment) preflight(ctx context.Context) error {
	// talosctl takes DOCKER_HOST or the default socket, never the Docker context: both must mean one daemon.
	daemon, err := e.docker(ctx, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return err
	}
	if talos := cmp.Or(os.Getenv("DOCKER_HOST"), "unix:///var/run/docker.sock"); daemon != talos {
		return fmt.Errorf("docker uses %s and talosctl would use %s: set DOCKER_HOST and unset DOCKER_CONTEXT", daemon, talos)
	}
	e.daemon = daemon
	if err = e.named(ctx); err != nil {
		return fmt.Errorf("the name of this run is taken: %w", err)
	}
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

// absent says that no image has this name. A question that fails is an error, never "absent".
func (e *environment) absent(ctx context.Context, image string) (bool, error) {
	// "docker image ls" prints nothing for a name written with docker.io/, present or not.
	if strings.HasPrefix(image, "docker.io/") {
		return false, fmt.Errorf("image %s: write the name without docker.io/", image)
	}
	id, err := e.docker(ctx, "image", "ls", "--quiet", image)
	return err == nil && id == "", err
}

// repository is an image's name without its tag or digest.
func repository(image string) string {
	if name, _, pinned := strings.Cut(image, "@"); pinned {
		return name
	}
	return image[:strings.LastIndex(image, ":")]
}

// remember notes that an image was not there before the run pulls it, so that the removal takes it away.
// The pulled image can be one that is here by digest already, without this tag. Removing the tag would take that
// reference too, so the removal keeps such an image.
func (e *environment) remember(ctx context.Context, image string) error {
	gone, err := e.absent(ctx, image)
	if !gone {
		return err
	}
	list, err := e.docker(ctx, "image", "ls", "--no-trunc", "--format", "{{.Tag}} {{.ID}}",
		repository(image))
	if err != nil {
		return err
	}
	for _, line := range strings.Split(list, "\n") {
		if id, ok := strings.CutPrefix(line, "<none> "); ok {
			e.byDigest = append(e.byDigest, id)
		}
	}
	e.newImages = append(e.newImages, image)
	return nil
}

// claim is remember for an image the run builds: it never builds over one that is there.
func (e *environment) claim(ctx context.Context, image string) error {
	gone, err := e.absent(ctx, image)
	if err == nil && !gone {
		err = fmt.Errorf("an image %s is there", image)
	}
	if err == nil {
		e.newImages = append(e.newImages, image)
	}
	return err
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
		id, err := e.docker(ctx, "image", "ls", "--quiet", "--no-trunc", image)
		switch {
		case err != nil:
			problems = append(problems, err)
		case id == "": // never arrived
		case slices.Contains(e.byDigest, id):
			fmt.Printf("stays: image %s, you had it by digest before\n", image)
		default:
			if _, err = e.docker(ctx, "image", "rm", image); err != nil {
				fmt.Printf("stays: image %s (%v)\n", image, err)
			}
		}
	}
	for _, dir := range []string{"previous", "packages", "pulled", "certs", "state", "platform", "kube-cache"} {
		problems = append(problems, os.RemoveAll(filepath.Join(e.dir, dir)))
	}

	if err := e.named(ctx); err != nil {
		problems = append(problems, fmt.Errorf("left behind: %w", err))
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
