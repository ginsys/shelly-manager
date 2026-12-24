package main

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kubeconfig(t *testing.T, servers ...string) string {
	t.Helper()
	text := "apiVersion: v1\nkind: Config\nclusters:\n"
	for _, server := range servers {
		text += "- name: c\n  cluster:\n    server: " + server + "\n"
	}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	return path
}

func TestCheckCluster(t *testing.T) {
	own := ownCluster{
		name:      "sm959-abc",
		label:     "sm959-abc",
		published: "127.0.0.1:43901",
	}

	require.NoError(t, checkCluster(kubeconfig(t, "https://127.0.0.1:43901"), own))

	refused := map[string]struct {
		servers []string
		own     ownCluster
	}{
		"a foreign cluster":                  {servers: []string{"https://192.0.2.10:6443"}, own: own},
		"another cluster on this computer":   {servers: []string{"https://127.0.0.1:6443"}, own: own},
		"a second cluster in the file":       {servers: []string{"https://127.0.0.1:43901", "https://192.0.2.10:6443"}, own: own},
		"no cluster in the file":             {own: own},
		"a container of another cluster":     {servers: []string{"https://127.0.0.1:43901"}, own: ownCluster{name: own.name, label: "other", published: own.published}},
		"no published port":                  {servers: []string{"https://127.0.0.1:43901"}, own: ownCluster{name: own.name, label: own.label}},
		"a port published on every address":  {servers: []string{"https://0.0.0.0:43901"}, own: ownCluster{name: own.name, label: own.label, published: "0.0.0.0:43901"}},
		"a cluster this run did not name":    {servers: []string{"https://127.0.0.1:43901"}, own: ownCluster{label: "", published: own.published}},
		"plain HTTP to the published number": {servers: []string{"http://127.0.0.1:43901"}, own: own},
	}
	for name, c := range refused {
		assert.Error(t, checkCluster(kubeconfig(t, c.servers...), c.own), name)
	}
	assert.Error(t, checkCluster(filepath.Join(t.TempDir(), "missing"), own), "no kubeconfig")
}

func TestCheckSubnet(t *testing.T) {
	want := netip.MustParsePrefix("10.59.0.0/24")
	free := []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16"), netip.MustParsePrefix("192.168.1.0/24")}
	assert.NoError(t, checkSubnet(want, free))
	for _, used := range []string{"10.59.0.0/24", "10.0.0.0/8", "10.59.0.128/25", "10.59.0.7/32"} {
		assert.Error(t, checkSubnet(want, append(free, netip.MustParsePrefix(used))), used)
	}
}
