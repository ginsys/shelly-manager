package deploytest

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What only a running cluster would show, held against the files the cluster reads.

// The server image sets no ENTRYPOINT, so a Deployment with args alone would replace its command and
// start a program that does not exist.
func TestServerCommandIsTheImagesBinary(t *testing.T) {
	file, err := os.ReadFile(filepath.Join(Dir(), "..", "docker", "Dockerfile.manager"))
	require.NoError(t, err)
	last := func(pattern string) string {
		found := regexp.MustCompile(pattern).FindAllSubmatch(file, -1)
		require.NotEmpty(t, found, pattern)
		return string(found[len(found)-1][1])
	}
	binary := path.Join(last(`(?m)^WORKDIR (\S+)`), last(`(?m)^CMD \["([^"]+)"`))

	dep := Render(t, minimal()).Find("Deployment", "shelly-manager")
	require.NotNil(t, dep)
	assert.Equal(t, []any{binary}, dep.Get("spec", "template", "spec", "containers", 0, "command"))
	assert.Equal(t, []any{"server", "--config=/etc/shelly-manager/shelly-manager.yaml"},
		dep.Get("spec", "template", "spec", "containers", 0, "args"))
}

// Flux leaves an object it skipped out of "wait", and it skips a Cluster that exists. The database part
// names the Cluster, so that the server waits for it on a retry and on a reinstall too.
func TestDatabaseIsReadyOnlyWhenItsClusterIs(t *testing.T) {
	database := Render(t, minimal(db(inCluster))).Find("Kustomization", "shelly-manager-database")
	require.NotNil(t, database)
	assert.Equal(t, false, database.Get("spec", "wait"))
	assert.Equal(t, []any{map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1", "kind": "Cluster", "name": "shelly-manager-db", "namespace": Namespace,
	}}, database.Get("spec", "healthChecks"))
	assert.Equal(t, []any{map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1", "kind": "Cluster",
		"current": "status.conditions.exists(c, c.type == 'Ready' && c.status == 'True')",
	}}, database.Get("spec", "healthCheckExprs"))
}

// A gateway that cannot check the pod's certificate says so on the BackendTLSPolicy, not on the route.
func TestRouteWaitsForTheBackendTLSPolicy(t *testing.T) {
	route := Render(t, minimal(gatewayRoute)).Find("Kustomization", "shelly-manager-route")
	require.NotNil(t, route)
	ready := func(list, which string) string {
		condition := func(kind string) string {
			return "p.conditions.exists(c, c.type == '" + kind + "' && c.status == 'True' && c.observedGeneration == metadata.generation)"
		}
		return "status." + list + ".exists(p, " + which + condition("Accepted") + " && " + condition("ResolvedRefs") + ")"
	}
	// Only the configured Gateway's answer counts: a policy may still hold the previous one's. The status
	// may leave the namespace out, which then means the policy's own.
	gateway := "p.ancestorRef.name == 'internal' && " +
		"(has(p.ancestorRef.namespace) ? p.ancestorRef.namespace : metadata.namespace) == 'gateway' && "
	assert.Equal(t, []any{
		map[string]any{"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute", "current": ready("parents", "")},
		map[string]any{"apiVersion": "gateway.networking.k8s.io/v1", "kind": "BackendTLSPolicy", "current": ready("ancestors", gateway)},
	}, route.Get("spec", "healthCheckExprs"))
}
