package deploytest

import (
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/ginsys/shelly-manager/internal/config"
)

// secretNames are the settings the server takes a secret in. None may stand in the settings file.
var secretNames = []string{
	"SHELLY_DATABASE_DSN", "SHELLY_DATABASE_PASSWORD", "SHELLY_DATABASE_USERNAME", "SHELLY_NOTIFICATIONS_EMAIL_SMTP_PASSWORD",
	"SHELLY_SECURITY_ADMIN_API_KEY", "SHELLY_SECURITY_AGENT_API_KEY", "SHELLY_SECURITY_METRICS_API_KEY", "SHELLY_API_KEY",
	"SHELLY_PROVISIONING_AGENT_SEED", "SHELLY_SECURITY_ENCRYPTION_KEY", "SHELLY_SECURITY_ENCRYPTION_KEY_OLD",
}

// serverNames is every environment name the server reads: SHELLY_ and each configuration key it knows.
func serverNames(t *testing.T) []string {
	t.Helper()
	_, err := config.Load("../../configs/shelly-manager.yaml")
	require.NoError(t, err)
	var names []string
	for _, key := range viper.AllKeys() {
		names = append(names, "SHELLY_"+strings.ToUpper(strings.ReplaceAll(key, ".", "_")))
	}
	return names
}

func flatten(prefix string, v any, out map[string]any) {
	if m, ok := v.(map[string]any); ok && len(m) > 0 {
		for k, child := range m {
			flatten(prefix+"_"+strings.ToUpper(k), child, out)
		}
		return
	}
	out[prefix] = v
}

// No rendered object holds a secret value: there is no Secret, the settings file holds no secret setting
// and no URL with a user, and every secret environment variable comes from a Secret.
func TestNoSecretValues(t *testing.T) {
	readable := serverNames(t)
	for _, c := range installations() {
		t.Run(c.name, func(t *testing.T) {
			r := Render(t, c.params)
			assert.Nil(t, r.Find("Secret", ""))

			text, _ := settingsMap(t, r).Get("data", "shelly-manager.yaml").(string)
			var settings map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(text), &settings))
			flat := map[string]any{}
			flatten("SHELLY", settings, flat)
			// The database options are a free set in the server's configuration; a user name is no secret.
			known := append(slices.Clone(readable), "SHELLY_DATABASE_OPTIONS_SSLMODE", "SHELLY_DATABASE_OPTIONS_SSLROOTCERT")
			for name, value := range flat {
				assert.Contains(t, known, name, "a setting the server does not read")
				switch name {
				case "SHELLY_DATABASE_USERNAME":
				case "SHELLY_DATABASE_DSN":
					// The MySQL connection text holds the password. The others name no user.
					assert.NotEqual(t, "mysql", flat["SHELLY_DATABASE_PROVIDER"], "a MySQL connection text")
				default:
					assert.NotContains(t, secretNames, name)
				}
				if s, ok := value.(string); ok && strings.Contains(s, "://") {
					u, err := url.Parse(s)
					require.NoError(t, err)
					assert.Nil(t, u.User, name)
					assert.Empty(t, u.RawQuery, name)
				}
			}

			env, _ := r.Find("Deployment", "shelly-manager").Get("spec", "template", "spec", "containers", 0, "env").([]any)
			require.NotEmpty(t, env)
			for _, e := range env {
				entry := Object(e.(map[string]any))
				name, _ := entry.Get("name").(string)
				assert.Contains(t, append(slices.Clone(readable), secretNames...), name)
				if slices.Contains(secretNames, name) {
					assert.Nil(t, entry.Get("value"), name)
					assert.NotNil(t, entry.Get("valueFrom", "secretKeyRef"), name)
				}
			}
		})
	}
}

// The pod keeps the protection it has today, gets no Kubernetes API token, and mounts Secrets by key only.
func TestPodKeepsItsProtection(t *testing.T) {
	for _, c := range installations() {
		t.Run(c.name, func(t *testing.T) {
			r := Render(t, c.params)
			account := r.Find("ServiceAccount", "shelly-manager")
			require.NotNil(t, account)
			assert.Equal(t, false, account["automountServiceAccountToken"])

			dep := r.Find("Deployment", "shelly-manager")
			pod := Object(dep.Get("spec", "template", "spec").(map[string]any))
			assert.Equal(t, false, pod["automountServiceAccountToken"])
			assert.Equal(t, "shelly-manager", pod["serviceAccountName"])
			assert.Equal(t, map[string]any{"runAsNonRoot": true, "runAsUser": 10001, "fsGroup": 10001,
				"seccompProfile": map[string]any{"type": "RuntimeDefault"}}, pod["securityContext"])
			for _, key := range []string{"hostNetwork", "hostPID", "hostIPC", "initContainers"} {
				assert.Nil(t, pod[key], key)
			}
			assert.Len(t, pod["containers"], 1)
			assert.Equal(t, map[string]any{
				"allowPrivilegeEscalation": false,
				"readOnlyRootFilesystem":   true,
				"capabilities":             map[string]any{"drop": []any{"ALL"}},
			}, pod.Get("containers", 0, "securityContext"))

			for _, v := range pod["volumes"].([]any) {
				volume := Object(v.(map[string]any))
				assert.Nil(t, volume["hostPath"], volume.Get("name"))
				if volume.Get("secret") != nil {
					// Only these files of these Secrets: never a whole Secret, and never a CA's private key.
					name, _ := volume.Get("name").(string)
					files := map[string][]string{"database-ca": {"ca.crt"}, "router-ca": {"ca.crt"}, "tls": {"tls.crt", "tls.key"}}[name]
					var want []any
					for _, f := range files {
						want = append(want, map[string]any{"key": f, "path": f})
					}
					assert.Equal(t, want, volume.Get("secret", "items"), "volume %s", name)
				}
			}
		})
	}
}

// Kubernetes waits for a start longer than the server's own upgrade wait, gives a stopping pod its time, and
// each wait around these is longer than the one inside it.
func TestTimeLimits(t *testing.T) {
	r := Render(t, minimal(db(inCluster)))
	dep := r.Find("Deployment", "shelly-manager")
	container := Object(dep.Get("spec", "template", "spec", "containers", 0).(map[string]any))

	assert.Equal(t, "/livez", container.Get("startupProbe", "httpGet", "path"))
	assert.Equal(t, "/livez", container.Get("livenessProbe", "httpGet", "path"))
	assert.Equal(t, "/readyz", container.Get("readinessProbe", "httpGet", "path"))
	assert.Equal(t, []any{"sleep", "10"}, container.Get("lifecycle", "preStop", "exec", "command"))

	seconds := func(v any) int {
		n, ok := v.(int)
		require.True(t, ok, "not a number: %v", v)
		return n
	}
	minutes := func(v any) int {
		d, err := time.ParseDuration(v.(string))
		require.NoError(t, err)
		return int(d.Seconds())
	}
	startup := seconds(container.Get("startupProbe", "failureThreshold")) * seconds(container.Get("startupProbe", "periodSeconds"))
	stop := seconds(dep.Get("spec", "template", "spec", "terminationGracePeriodSeconds"))
	deadline := seconds(dep.Get("spec", "progressDeadlineSeconds"))
	app := minutes(r.Find("Kustomization", "shelly-manager-app").Get("spec", "timeout"))
	step := minutes(Rendered{Flux: plain(t, "install")}.Find("ResourceSet", "").Get("spec", "steps", 0, "timeout"))

	assert.Greater(t, startup, 15*60, "the server may wait 15 minutes for another server's upgrade")
	assert.Equal(t, 6*60, stop)
	assert.Less(t, startup+stop, deadline)
	assert.Less(t, deadline, app)
	assert.Less(t, app, step)
}

// The Flux account gets the rights to manage what is rendered, in its namespace, and no others.
func TestReconcilerRights(t *testing.T) {
	objects := plain(t, "prerequisites")
	rendered := Rendered{Flux: objects}

	install := Rendered{Flux: plain(t, "install")}.Find("ResourceSet", "shelly-manager")
	require.NotNil(t, install)
	assert.Equal(t, "shelly-manager-reconciler", install.Get("spec", "serviceAccountName"), "the ResourceSet itself is limited")

	assert.Nil(t, rendered.Find("ClusterRole", ""))
	assert.Nil(t, rendered.Find("ClusterRoleBinding", ""))
	role := rendered.Find("Role", "shelly-manager-reconciler")
	require.NotNil(t, role)
	binding := rendered.Find("RoleBinding", "shelly-manager-reconciler")
	require.NotNil(t, binding)
	assert.Equal(t, "shelly-manager-reconciler", binding.Get("subjects", 0, "name"))
	require.NotNil(t, rendered.Find("ServiceAccount", "shelly-manager-reconciler"))

	got := map[string]string{} // "group/resource" to verbs
	rules, _ := role["rules"].([]any)
	for _, rule := range rules {
		m := Object(rule.(map[string]any))
		assert.Nil(t, m["resourceNames"])
		var verbs []string
		for _, v := range m["verbs"].([]any) {
			verbs = append(verbs, v.(string))
		}
		for _, group := range m["apiGroups"].([]any) {
			for _, resource := range m["resources"].([]any) {
				got[group.(string)+"/"+resource.(string)] = strings.Join(verbs, ",")
			}
		}
	}

	const (
		read = "get,list,watch"
		keep = "get,list,watch,create,update,patch"
		full = "get,list,watch,create,update,patch,delete"
	)
	assert.Equal(t, map[string]string{
		"/configmaps": full, "/services": full, "/serviceaccounts": full, "/pods": read,
		"/persistentvolumeclaims":                      keep,
		"apps/deployments":                             full,
		"apps/statefulsets":                            full,
		"apps/replicasets":                             read,
		"policy/poddisruptionbudgets":                  full,
		"networking.k8s.io/ingresses":                  full,
		"gateway.networking.k8s.io/httproutes":         full,
		"gateway.networking.k8s.io/backendtlspolicies": full,
		"monitoring.coreos.com/servicemonitors":        full,
		"source.toolkit.fluxcd.io/ocirepositories":     full,
		"kustomize.toolkit.fluxcd.io/kustomizations":   full,
		"fluxcd.controlplane.io/resourcesets":          full,
		"postgresql.cnpg.io/clusters":                  keep,
		"postgresql.cnpg.io/scheduledbackups":          keep,
	}, got, "the input provider is not here: the Flux Operator reads it with its own account")

	// Every kind an installation renders is one of them.
	resources := map[string]string{
		"ConfigMap": "configmaps", "Service": "services", "ServiceAccount": "serviceaccounts",
		"PersistentVolumeClaim": "persistentvolumeclaims", "Deployment": "deployments",
		"PodDisruptionBudget": "poddisruptionbudgets", "Ingress": "ingresses", "HTTPRoute": "httproutes",
		"BackendTLSPolicy": "backendtlspolicies", "ServiceMonitor": "servicemonitors",
		"OCIRepository": "ocirepositories", "Kustomization": "kustomizations", "Cluster": "clusters",
		"ScheduledBackup": "scheduledbackups", "StatefulSet": "statefulsets",
	}
	for _, c := range installations() {
		for _, o := range Render(t, c.params).All() {
			version, _ := o["apiVersion"].(string)
			group, _, grouped := strings.Cut(version, "/")
			if !grouped {
				group = ""
			}
			assert.Contains(t, got, group+"/"+resources[o.Kind()], "%s: %s", c.name, o.Kind())
		}
	}
}
