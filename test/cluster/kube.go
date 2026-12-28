package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const namespace = "shelly-manager"

// ownPreferences is set on every kubectl call, all of which carry the kubeconfig of this run's cluster. A
// preference file of the user can make "delete" ask first; with no input it then deletes nothing and still
// exits 0. It holds for this throwaway cluster only.
const ownPreferences = "KUBERC=off"

// kube talks to the cluster of this run. guardedKube is the only way to get one.
type kube struct{ e *environment }

// guardedKube reads what Docker says of the control plane this run named, and refuses a kubeconfig that
// leads anywhere else.
func (e *environment) guardedKube(ctx context.Context) (*kube, error) {
	node := e.name + "-controlplane-1"
	label, err := e.docker(ctx, "inspect", "--format", `{{index .Config.Labels "talos.cluster.name"}}`, node)
	if err != nil {
		return nil, err
	}
	published, err := e.docker(ctx, "port", node, "6443/tcp")
	if err != nil {
		return nil, err
	}
	if err = checkCluster(e.kubeconfig, ownCluster{name: e.name, label: label, published: published}); err != nil {
		return nil, err
	}
	return &kube{e: e}, nil
}

// own are the flags of every kubectl call: this run's cluster, and a cache in this run's directory.
func (k *kube) own() []string {
	return []string{"--kubeconfig", k.e.kubeconfig, "--cache-dir", filepath.Join(k.e.dir, "kube-cache")}
}

func (k *kube) kubectl(ctx context.Context, c command) (string, error) {
	c.args, c.env = append(k.own(), c.args...), []string{ownPreferences}
	return k.e.tool(ctx, kubectlTool, "kubectl", c)
}

func (k *kube) run(ctx context.Context, stdin []byte, args ...string) (string, error) {
	return k.kubectl(ctx, command{args: args, stdin: stdin})
}

// hidden is run for a call whose input holds a key: a rejected object comes back in the error text.
func (k *kube) hidden(ctx context.Context, stdin []byte, args ...string) (string, error) {
	return k.kubectl(ctx, command{args: args, stdin: stdin, secret: true})
}

// remove deletes objects, each written as "kind/name", and reads them back: exit 0 proves nothing.
func (k *kube) remove(ctx context.Context, objects []string, flags ...string) error {
	if _, err := k.ns(ctx, slices.Concat([]string{"delete"}, objects, flags)...); err != nil {
		return err
	}
	return waitFor(ctx, 2*time.Minute, "deleted "+strings.Join(objects, " "), func(ctx context.Context) error {
		left, err := k.ns(ctx, slices.Concat([]string{"get"}, objects, []string{"--ignore-not-found", "--output", "name"})...)
		if err == nil && strings.TrimSpace(left) != "" {
			err = fmt.Errorf("still there: %s", strings.Join(strings.Fields(left), " "))
		}
		return err
	})
}

func (k *kube) ctl(ctx context.Context, args ...string) (string, error) {
	return k.run(ctx, nil, args...)
}

// ns runs kubectl in the namespace of the installation.
func (k *kube) ns(ctx context.Context, args ...string) (string, error) {
	return k.ctl(ctx, append([]string{"--namespace", namespace}, args...)...)
}

func (k *kube) apply(ctx context.Context, manifest string) error {
	_, err := k.run(ctx, []byte(manifest), "--namespace", namespace, "apply", "--filename", "-")
	return err
}

func (k *kube) get(ctx context.Context, into any, args ...string) error {
	text, err := k.ns(ctx, append(append([]string{"get"}, args...), "--output", "json")...)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(text), into)
}

// names lists the objects of a kind, as "kind/name".
func (k *kube) names(ctx context.Context, args ...string) ([]string, error) {
	text, err := k.ns(ctx, append(append([]string{"get"}, args...), "--output", "name")...)
	return strings.Fields(text), err
}

type condition struct {
	Type, Status, Reason, Message string
}

type object struct {
	Metadata struct {
		Name, UID         string
		Generation        int64
		DeletionTimestamp *string
		Annotations       map[string]string
	}
	Status struct {
		ObservedGeneration     int64
		Conditions             []condition
		LastHandledReconcileAt string
	}
}

// readyCondition reports an error until the object says it is ready, for what it holds now.
func (k *kube) readyCondition(ctx context.Context, kind, name string) error {
	var o object
	if err := k.get(ctx, &o, kind, name); err != nil {
		return err
	}
	for _, c := range o.Status.Conditions {
		if c.Type == "Ready" {
			if c.Status == "True" && (o.Status.ObservedGeneration == 0 || o.Status.ObservedGeneration == o.Metadata.Generation) {
				return nil
			}
			return fmt.Errorf("%s %s is not ready: %s: %s", kind, name, c.Reason, c.Message)
		}
	}
	return fmt.Errorf("%s %s has no Ready condition yet", kind, name)
}

// refusal reports an error until the object is not ready and its message holds the text.
func (k *kube) refusal(ctx context.Context, kind, name, text string) error {
	var o object
	if err := k.get(ctx, &o, kind, name); err != nil {
		return err
	}
	for _, c := range o.Status.Conditions {
		if c.Type == "Ready" && c.Status == "False" && strings.Contains(c.Message, text) {
			return nil
		}
	}
	return fmt.Errorf("%s %s does not say %q: %+v", kind, name, text, o.Status.Conditions)
}

type server struct {
	image, settings string
	want            int
}

type deployment struct {
	Metadata struct{ Generation int64 }
	Spec     struct {
		Replicas int
		Template struct {
			Spec struct {
				Containers []struct{ Image string }
				Volumes    []struct {
					Name      string
					ConfigMap struct{ Name string }
				}
			}
		}
	}
	Status struct {
		ObservedGeneration                               int64
		Replicas, UpdatedReplicas, ReadyReplicas, Failed int
	}
}

// server reads what the Deployment asks for, and reports an error while pods are still being replaced.
func (k *kube) server(ctx context.Context) (server, error) {
	var d deployment
	if err := k.get(ctx, &d, "deployment", "shelly-manager"); err != nil {
		return server{}, err
	}
	s := server{want: d.Spec.Replicas}
	for _, c := range d.Spec.Template.Spec.Containers {
		s.image = c.Image
	}
	for _, v := range d.Spec.Template.Spec.Volumes {
		if v.Name == "settings" {
			s.settings = v.ConfigMap.Name
		}
	}
	st := d.Status
	if st.ObservedGeneration != d.Metadata.Generation || st.Replicas != s.want || st.UpdatedReplicas != s.want || st.ReadyReplicas != s.want {
		return s, fmt.Errorf("pods: %d wanted, %d there, %d new, %d ready", s.want, st.Replicas, st.UpdatedReplicas, st.ReadyReplicas)
	}
	return s, nil
}

type pod struct {
	Metadata struct {
		Name, UID         string
		DeletionTimestamp *string
	}
	Spec struct {
		NodeName   string
		Containers []struct{ Image string }
	}
	Status struct {
		Phase             string
		Conditions        []condition
		ContainerStatuses []struct {
			RestartCount int
			State        struct {
				Running    *struct{}
				Terminated *ending
			}
		}
	}
}

// ending is how a container ended, as Kubernetes reports it.
type ending struct {
	ExitCode int
	Reason   string
}

// terminated reads what "kubectl get pod --watch --output json" printed, one object after another, and reports
// how the container ended. An object that is not whole yet ends the reading.
func terminated(watched string) (ending, error) {
	decoder := json.NewDecoder(strings.NewReader(watched))
	for {
		var p pod
		if decoder.Decode(&p) != nil {
			return ending{}, errors.New("the container has not been seen to end")
		}
		if c := p.Status.ContainerStatuses; len(c) == 1 && c[0].State.Terminated != nil {
			return *c[0].State.Terminated, nil
		}
	}
}

// followed is a kubectl call that goes on printing until it is stopped.
type followed struct {
	mu      sync.Mutex
	printed bytes.Buffer
	stop    func()
}

func (f *followed) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.printed.Write(p)
}

func (f *followed) text() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.printed.String()
}

// follow starts kubectl in the namespace of the installation and keeps what it prints.
func (k *kube) follow(ctx context.Context, args ...string) (*followed, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, "mise", k.e.pinned(kubectlTool, "kubectl",
		append(k.own(), append([]string{"--namespace", namespace}, args...)...))...)
	cmd.Dir = k.e.repo
	cmd.Env = append(os.Environ(), ownPreferences)
	f := &followed{}
	cmd.Stdout, cmd.Stderr = f, k.e.log
	cmd.WaitDelay = 5 * time.Second
	_, _ = fmt.Fprintf(k.e.log, "%s + kubectl %s\n", time.Now().Format(time.TimeOnly), strings.Join(args, " "))
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	f.stop = sync.OnceFunc(func() {
		cancel()
		_ = cmd.Wait()
	})
	return f, nil
}

func (k *kube) pods(ctx context.Context) ([]pod, error) {
	var list struct{ Items []pod }
	err := k.get(ctx, &list, "pods", "--selector", "app.kubernetes.io/name=shelly-manager")
	return list.Items, err
}

// replicaSet names the ReplicaSet of the one server pod. A change of the pod template gives another name.
func (k *kube) replicaSet(ctx context.Context) (string, error) {
	pods, err := k.pods(ctx)
	if err != nil {
		return "", err
	}
	if len(pods) != 1 {
		return "", fmt.Errorf("expected one server pod, not %d", len(pods))
	}
	name := pods[0].Metadata.Name
	return name[:max(0, strings.LastIndex(name, "-"))], nil
}

// uids identifies the server pods, to see that none was replaced.
func (k *kube) uids(ctx context.Context) (string, error) {
	pods, err := k.pods(ctx)
	ids := make([]string, 0, len(pods))
	for _, p := range pods {
		ids = append(ids, p.Metadata.UID)
	}
	slices.Sort(ids)
	return strings.Join(ids, " "), err
}

var forwarding = regexp.MustCompile(`Forwarding from 127\.0\.0\.1:(\d+)`)

// endpoint is one port of a Service of the installation; tls is nil where it speaks plain HTTP.
type endpoint struct {
	service string
	port    int
	tls     *tls.Config
}

// api sends one request to the server through "kubectl port-forward", as the guide does.
func (k *kube) api(ctx context.Context, method, path, key string, body []byte) (int, http.Header, []byte, error) {
	header := http.Header{}
	if key != "" {
		header.Set("X-API-Key", key)
	}
	return k.send(ctx, endpoint{service: "shelly-manager", port: 8080}, method, path, header, body)
}

// send sends one request to an endpoint through "kubectl port-forward".
func (k *kube) send(ctx context.Context, to endpoint, method, path string, header http.Header, body []byte) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	forward := exec.CommandContext(ctx, "mise", k.e.pinned(kubectlTool, "kubectl",
		append(k.own(), "--namespace", namespace, "port-forward", "service/"+to.service, ":"+strconv.Itoa(to.port)))...)
	forward.Dir = k.e.repo
	forward.Env = append(os.Environ(), ownPreferences)
	output, err := forward.StdoutPipe()
	if err != nil {
		return 0, nil, nil, err
	}
	forward.Stderr = k.e.log
	forward.WaitDelay = 5 * time.Second
	if err = forward.Start(); err != nil {
		return 0, nil, nil, err
	}
	defer func() {
		_ = forward.Process.Kill()
		_ = forward.Wait()
	}()
	lines := bufio.NewScanner(output)
	port := ""
	for port == "" && lines.Scan() {
		if found := forwarding.FindStringSubmatch(lines.Text()); found != nil {
			port = found[1]
		}
	}
	if port == "" {
		return 0, nil, nil, fmt.Errorf("port-forward to the server did not start")
	}
	go func() { _, _ = io.Copy(io.Discard, output) }()

	scheme, client := "http://", http.DefaultClient
	if to.tls != nil {
		scheme = "https://"
		client = &http.Client{Transport: &http.Transport{TLSClientConfig: to.tls, DisableKeepAlives: true}}
	}
	request, err := http.NewRequestWithContext(ctx, method, scheme+"127.0.0.1:"+port+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	maps.Copy(request.Header, header)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	return response.StatusCode, response.Header, content, err
}

// diagnose writes what an administrator would look at, never a Secret.
func (e *environment) diagnose() {
	if e.kube == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var all strings.Builder
	show := func(args ...string) {
		text, err := e.kube.ctl(ctx, args...)
		fmt.Fprintf(&all, "### kubectl %s\n%s\n", strings.Join(args, " "), text)
		if err != nil {
			fmt.Fprintf(&all, "%v\n", err)
		}
	}
	show("get", "--namespace", namespace, "resourcesets,kustomizations,ocirepositories,deployments,configmaps,pvc,jobs", "--output", "yaml")
	show("get", "--namespace", namespace, "pods", "--output", "wide")
	show("get", "--all-namespaces", "events", "--sort-by=.lastTimestamp")
	// The last namespace holds an external database, where there is one.
	for _, ns := range []string{namespace, "flux-system", databaseNamespace} {
		pods, err := e.kube.ctl(ctx, "get", "--namespace", ns, "pods", "--output", "name")
		if err != nil {
			fmt.Fprintf(&all, "%v\n", err)
		}
		for _, name := range strings.Fields(pods) {
			// The server logs every request, and under load that is soon more than a few hundred lines.
			show("logs", "--namespace", ns, name, "--tail=3000")
		}
	}
	path := filepath.Join(e.dir, "diagnosis.txt")
	if err := os.WriteFile(path, []byte(all.String()), 0o600); err != nil {
		fmt.Println("diagnosis not written:", err)
		return
	}
	fmt.Println("diagnosis:", path)
}
