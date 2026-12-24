package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"

	"gopkg.in/yaml.v3"
)

// ownCluster is what this run knows about the cluster it made: the name it chose, and what Docker says of the
// control plane container of that name.
type ownCluster struct {
	name      string // chosen by this run
	label     string // the container's talos.cluster.name label
	published string // where Docker publishes the container's port 6443
}

// checkCluster refuses a kubeconfig that does not lead to the cluster this run made. It is read before the
// first write: nothing is ever applied to a cluster that was there before.
func checkCluster(kubeconfigPath string, own ownCluster) error {
	text, err := os.ReadFile(kubeconfigPath)
	if err != nil {
		return fmt.Errorf("kubeconfig of this run: %w", err)
	}
	var config struct {
		Clusters []struct {
			Cluster struct {
				Server string `yaml:"server"`
			} `yaml:"cluster"`
		} `yaml:"clusters"`
	}
	if err = yaml.Unmarshal(text, &config); err != nil {
		return fmt.Errorf("kubeconfig of this run: %w", err)
	}
	if own.name == "" || own.label != own.name {
		return fmt.Errorf("the container is of cluster %q, this run made %q", own.label, own.name)
	}
	host, _, err := net.SplitHostPort(own.published)
	if err != nil || host != "127.0.0.1" {
		return fmt.Errorf("the API of the cluster is published at %q, not on 127.0.0.1", own.published)
	}
	if len(config.Clusters) != 1 {
		return errors.New("the kubeconfig of this run must name exactly one cluster")
	}
	if server, want := config.Clusters[0].Cluster.Server, "https://"+own.published; server != want {
		return fmt.Errorf("the kubeconfig leads to %q, this run's cluster is at %q", server, want)
	}
	return nil
}

// checkSubnet refuses a test network that a route or a Docker network of this computer already covers.
func checkSubnet(want netip.Prefix, used []netip.Prefix) error {
	for _, other := range used {
		if want.Overlaps(other) {
			return fmt.Errorf("the test network %s overlaps %s, which this computer already uses", want, other)
		}
	}
	return nil
}
