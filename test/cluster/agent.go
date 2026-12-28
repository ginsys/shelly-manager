package main

// The Wi-Fi agent's pod, as far as a cluster without a Wi-Fi card allows: where it runs, what it says there, and
// that it goes away again.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	agentPod      = "shelly-agent-0"
	agentSelector = "app.kubernetes.io/name=shelly-agent"
	// agentImage is the agent's image in the registry of the run.
	agentImage = "/shelly-provisioner:" + next
)

// startsAgent reports whether this run has the proof that starts the agent: the Flux route, on SQLite.
func (e *environment) startsAgent() bool { return e.route == "flux" && e.database == "sqlite" }

// mount is one mount of a container, as "docker inspect" reports it.
type mount struct{ Type, Source, Destination string }

// reachesRun reports whether a mount can give a container the /run of this computer. Of what is mounted at or
// under /run, only a tmpfs is surely the container's own: a volume can be a directory of this computer.
func reachesRun(m mount) bool {
	under := func(path, dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }
	if m.Type == "bind" && (m.Source == "/" || under(m.Source, "/run") || under(m.Source, "/var/run")) {
		return true
	}
	return m.Type != "tmpfs" && under(m.Destination, "/run")
}

// ownRun reports an error unless every node has a /run of its own. The agent talks to the NetworkManager behind
// the D-Bus socket of its node, and that must never be the one of this computer.
func (e *environment) ownRun(ctx context.Context, nodes ...string) error {
	for _, node := range nodes {
		text, err := e.docker(ctx, "inspect", "--format", "{{json .Mounts}}", node)
		if err != nil {
			return err
		}
		var mounts []mount
		if err = json.Unmarshal([]byte(text), &mounts); err != nil {
			return err
		}
		if i := slices.IndexFunc(mounts, reachesRun); i >= 0 {
			return fmt.Errorf("%s has %s of this computer at %s: no agent may run there", node, mounts[i].Source, mounts[i].Destination)
		}
	}
	return nil
}

// agentSecrets makes what an administrator creates before the agent: the certificate of the server's pod, the CA
// that the agent trusts, and the agent's key and seed.
func (s *installation) agentSecrets(ctx context.Context) error {
	name := "shelly-manager." + namespace + ".svc"
	certificate, key, err := s.e.ca.issue(name, []string{name, agentPortName}, nil)
	if err != nil {
		return err
	}
	if s.agentKey, err = newKey(); err != nil {
		return err
	}
	// The seed goes to standard output, which the run does not log.
	seed, err := s.e.docker(ctx, "run", "--rm", "--network", "none", s.e.registry+agentImage, "./shelly-provisioner", "seed")
	if err != nil {
		return err
	}
	authority, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]string{"name": "shelly-manager-ca"}, "data": map[string]string{"ca.crt": string(s.e.ca.pem)}})
	if err != nil {
		return err
	}
	return errors.Join(
		s.secret(ctx, namespace, "shelly-manager-tls", map[string][]byte{"tls.crt": certificate, "tls.key": key}),
		s.secret(ctx, namespace, "shelly-agent-key", map[string][]byte{"agent-api-key": []byte(s.agentKey)}),
		s.secret(ctx, namespace, "shelly-agent-seed", map[string][]byte{"agent-seed": []byte(seed)}),
		s.k.apply(ctx, string(authority)),
	)
}

// agentOn applies the parameters with the agent switched on for the nodes of this name.
func (s *installation) agentOn(ctx context.Context, on bool, node string) error {
	s.parameters["agent"] = map[string]any{"enabled": on, "nodeSelector": map[string]any{"kubernetes.io/hostname": node},
		"interface": "wlan0", "seedSecret": "shelly-agent-seed"}
	return s.applyObjects(ctx)
}

// agent is the last proof of its run: from here on the server speaks only HTTPS.
func (s *installation) agent(ctx context.Context) (string, error) {
	worker := s.e.name + "-worker-1"
	if err := s.e.ownRun(ctx, s.e.name+"-controlplane-1", worker); err != nil {
		return "", err
	}
	// As the guide says: a namespace with Pod Security has to be privileged for the agent's pod.
	if _, err := s.k.ctl(ctx, "label", "namespace", namespace, "pod-security.kubernetes.io/enforce=privileged"); err != nil {
		return "", err
	}
	if err := s.agentSecrets(ctx); err != nil {
		return "", err
	}
	// The run went back to the older server before this proof, which is of this tree's server: it alone knows
	// "adminAuth: none" and the agent's own port.
	s.tag = next
	if err := s.prerequisites(ctx); err != nil {
		return "", err
	}
	if err := s.applyObjects(ctx); err != nil {
		return "", err
	}
	if _, err := s.waitRunning(ctx, s.tag); err != nil {
		return "", err
	}
	s.parameters["internalTLSSecret"] = "shelly-manager-tls"
	s.parameters["internalTLSCAConfigMap"] = "shelly-manager-ca"
	s.parameters["agentKeySecret"] = "shelly-agent-key"
	// The CA parameter is taken only with a route, a monitor or an "agent" map.
	s.parameters["agent"] = map[string]any{"enabled": false}
	old, err := s.running(ctx, s.tag)
	if err != nil {
		return "", err
	}
	if err = s.applyObjects(ctx); err != nil {
		return "", err
	}
	// The installation still reads ready from before. TLS is in the settings file, so wait for the new file's
	// name, and for the old pod to be gone.
	var servers string
	err = waitFor(ctx, 12*time.Minute, "a new server pod serves TLS", func(ctx context.Context) (err error) {
		now, err := s.running(ctx, s.tag)
		if err != nil {
			return err
		}
		pods, err := s.k.pods(ctx)
		if err != nil {
			return err
		}
		if now.settings == old.settings || len(pods) != 1 {
			return fmt.Errorf("still %s, or the old pod is there: %d pods", now.settings, len(pods))
		}
		servers = pods[0].Metadata.UID
		return nil
	})
	if err != nil {
		return "", err
	}

	// A selector that fits no node: the pod waits, and the installation still reads ready.
	if err = s.agentOn(ctx, true, "no-such-node"); err != nil {
		return "", err
	}
	unschedulable := func(c condition) bool {
		return c.Type == "PodScheduled" && c.Status == "False" && c.Reason == "Unschedulable"
	}
	var waits string // the UID of the waiting pod
	err = waitFor(ctx, 3*time.Minute, "the scheduler finds no node for the agent's pod", func(ctx context.Context) (err error) {
		var p pod
		if err = s.k.get(ctx, &p, "pod", agentPod); err != nil {
			return err
		}
		if p.Status.Phase != "Pending" || !slices.ContainsFunc(p.Status.Conditions, unschedulable) {
			return fmt.Errorf("the pod is %s: %+v", p.Status.Phase, p.Status.Conditions)
		}
		waits = p.Metadata.UID
		_, err = s.running(ctx, s.tag)
		return err
	})
	if err != nil {
		return "", err
	}

	// The corrected selector replaces the waiting pod; nobody deletes it.
	if err = s.agentOn(ctx, true, worker); err != nil {
		return "", err
	}
	err = waitFor(ctx, 3*time.Minute, "a new agent pod runs, without a Wi-Fi card, and waits for approval", func(ctx context.Context) (err error) {
		var p pod
		if err = s.k.get(ctx, &p, "pod", agentPod); err != nil {
			return err
		}
		if p.Metadata.UID == waits || p.Spec.NodeName != worker {
			return fmt.Errorf("the waiting pod is still there, or the new one is on %q", p.Spec.NodeName)
		}
		log, err := s.k.ns(ctx, "logs", agentPod)
		if err != nil {
			return err
		}
		for _, line := range []string{"The Wi-Fi card cannot be used", "Waiting for the operator to approve this agent"} {
			if !strings.Contains(log, line) {
				return fmt.Errorf("the log does not say %q", line)
			}
		}
		// Read again, after the log: the agent has not ended over the card. A new value, so nothing of the first
		// read stays.
		var later pod
		if err = s.k.get(ctx, &later, "pod", agentPod); err != nil {
			return err
		}
		if c := later.Status.ContainerStatuses; later.Metadata.UID != p.Metadata.UID ||
			len(c) != 1 || c[0].State.Running == nil || c[0].RestartCount != 0 {
			return fmt.Errorf("the agent does not stay running: %+v", c)
		}
		return nil
	})
	if err != nil {
		return "", err
	}

	if err = s.agentOn(ctx, false, worker); err != nil {
		return "", err
	}
	err = waitFor(ctx, 3*time.Minute, "no agent", func(ctx context.Context) (err error) {
		left, err := s.k.names(ctx, "statefulsets,pods", "--selector", agentSelector)
		if err == nil && len(left) > 0 {
			err = fmt.Errorf("still there: %s", strings.Join(left, " "))
		}
		return err
	})
	if err != nil {
		return "", err
	}
	after, err := s.k.uids(ctx)
	if err == nil && after != servers {
		err = fmt.Errorf("the server's pods changed: %s, then %s", servers, after)
	}
	if err != nil {
		return "", err
	}
	if err = s.agentPort(ctx, worker); err != nil {
		return "", err
	}
	return "waited for a node, then ran without a Wi-Fi card and waited for approval; switched off, the server's pods stayed; " +
		"without an admin key it registered on its own port", nil
}

// agentPortName is the name of the agent's Service inside the cluster.
const agentPortName = "shelly-manager-agent." + namespace + ".svc"

// agents are the agents that the first port lists.
func (s *installation) agents(ctx context.Context, first endpoint, admin http.Header) ([]listedAgent, error) {
	status, _, content, err := s.k.send(ctx, first, http.MethodGet, "/api/v1/provisioner/agents", admin, nil)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("the agent list answered %d: %.300s", status, content)
	}
	if err != nil {
		return nil, err
	}
	var list struct {
		Data struct {
			Agents []listedAgent `json:"agents"`
		} `json:"data"`
	}
	err = json.Unmarshal(content, &list)
	return list.Data.Agents, err
}

type listedAgent struct {
	ID             string `json:"id"`
	EnrolmentState string `json:"enrolment_state"`
}

// agentPort takes the admin key away and gives the agent its own port: the agent must register there, and the first
// port must list it as pending.
func (s *installation) agentPort(ctx context.Context, node string) error {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(s.e.ca.pem)
	to := func(service string, port int) endpoint {
		return endpoint{service: service, port: port, tls: &tls.Config{
			RootCAs: roots, ServerName: service + "." + namespace + ".svc", MinVersion: tls.VersionTLS12}}
	}
	first, own := to("shelly-manager", 8080), to("shelly-manager-agent", 8081)

	// The agent registered on the first port before: forget it, so that only the new port can bring it back.
	admin := http.Header{}
	admin.Set("X-API-Key", s.key)
	known, err := s.agents(ctx, first, admin)
	if err != nil {
		return err
	}
	if len(known) != 1 {
		return fmt.Errorf("want the one agent of before, got %+v", known)
	}
	status, _, content, err := s.k.send(ctx, first, http.MethodDelete, "/api/v1/provisioner/agents/"+known[0].ID, admin, nil)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("deleting the agent answered %d: %.300s", status, content)
	}
	if err != nil {
		return err
	}

	s.parameters["adminAuth"] = "none"
	delete(s.parameters, "adminKeySecret")
	s.parameters["agentPort"] = map[string]any{"enabled": true}
	if err = s.agentOn(ctx, true, node); err != nil {
		return err
	}
	bearer := http.Header{}
	bearer.Set("Authorization", "Bearer "+s.agentKey)
	err = waitFor(ctx, 12*time.Minute, "the agent is pending, having registered on its own port", func(ctx context.Context) (err error) {
		log, err := s.k.ns(ctx, "logs", agentPod)
		if err != nil {
			return err
		}
		if !strings.Contains(log, "Waiting for the operator to approve this agent") {
			return errors.New("the agent's log does not say that it waits for approval")
		}
		list, err := s.agents(ctx, first, nil)
		if err == nil && (len(list) != 1 || list[0].EnrolmentState != "pending") {
			err = fmt.Errorf("the first port lists %+v", list)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, c := range []struct {
		to     endpoint
		path   string
		header http.Header
		want   int
	}{
		{first, "/api/v1/provisioner/health", bearer, http.StatusForbidden},
		{own, "/api/v1/provisioner/health", bearer, http.StatusOK},
		{own, "/", nil, http.StatusNotFound},
		{own, "/api/v1/provisioner/agents", bearer, http.StatusNotFound},
	} {
		status, _, content, err := s.k.send(ctx, c.to, http.MethodGet, c.path, c.header, nil)
		if err != nil {
			return err
		}
		if status != c.want {
			return fmt.Errorf("port %d, %s answered %d, not %d: %.300s", c.to.port, c.path, status, c.want, content)
		}
	}
	return nil
}
