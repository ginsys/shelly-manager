package deploytest

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The restore Job runs on the server's volume, so it keeps the server pod's protection, runs the release's
// server image, and names the database the rendered settings name.
func TestRestoreJob(t *testing.T) {
	job := RestoreJob(t)
	r := Render(t, minimal())
	dep := r.Find("Deployment", "shelly-manager")

	out, err := conform(t, schemas(t), []Object{job})
	require.NoError(t, err, out)
	assert.Contains(t, out, "Valid: 1, Invalid: 0, Errors: 0, Skipped: 0")

	assert.Equal(t, 0, job.Get("spec", "backoffLimit"), "a failed restore is not repeated by itself")
	assert.Equal(t, "Never", job.Get("spec", "template", "spec", "restartPolicy"), "the log of a failed restore stays")

	// The Service and the PodDisruptionBudget select the server's label.
	selected := r.Find("Service", "shelly-manager").Get("spec", "selector", "app.kubernetes.io/name")
	require.NotNil(t, selected)
	assert.NotEqual(t, selected, job.Get("spec", "template", "metadata", "labels", "app.kubernetes.io/name"))

	pod := Object(job.Get("spec", "template", "spec").(map[string]any))
	server := Object(dep.Get("spec", "template", "spec").(map[string]any))
	for _, key := range []string{"serviceAccountName", "automountServiceAccountToken", "securityContext"} {
		require.NotNil(t, server[key], key)
		assert.Equal(t, server[key], pod[key], key)
	}
	assert.Equal(t, "RuntimeDefault", pod.Get("securityContext", "seccompProfile", "type"), "as under Docker")
	for _, key := range []string{"hostNetwork", "hostPID", "hostIPC", "initContainers"} {
		assert.Nil(t, pod[key], key)
	}
	require.Len(t, pod["containers"], 1)
	container := Object(pod.Get("containers", 0).(map[string]any))
	for _, key := range []string{"image", "securityContext", "resources", "command"} {
		assert.Equal(t, server.Get("containers", 0, key), container[key], key)
	}

	// The same volume at the same place, and nothing else that is written to but /tmp.
	assert.Equal(t, []any{
		map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": "shelly-manager-data"}},
		map[string]any{"name": "tmp", "emptyDir": map[string]any{}},
	}, pod["volumes"])
	assert.Equal(t, []any{
		map[string]any{"name": "data", "mountPath": "/data"},
		map[string]any{"name": "tmp", "mountPath": "/tmp"},
	}, container["volumeMounts"])

	var settings struct {
		Database struct{ Provider, DSN string }
	}
	text, _ := settingsMap(t, r).Get("data", "shelly-manager.yaml").(string)
	require.NoError(t, yaml.Unmarshal([]byte(text), &settings))
	assert.Equal(t, []any{
		map[string]any{"name": "SHELLY_DATABASE_PROVIDER", "value": settings.Database.Provider},
		map[string]any{"name": "SHELLY_DATABASE_DSN", "value": settings.Database.DSN},
		// A backup of an encrypted database needs the key, and one of another key the old one.
		secretKey("SHELLY_SECURITY_ENCRYPTION_KEY", "shelly-manager-encryption", "encryption-key"),
		secretKey("SHELLY_SECURITY_ENCRYPTION_KEY_OLD", "shelly-manager-encryption", "encryption-key-old"),
	}, container["env"])
}
