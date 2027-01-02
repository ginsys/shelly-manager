package deploytest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every server takes the key of the database's passwords from the Secret that the installation names. The
// reference is optional: without the Secret the server starts, and says itself what to do.
func TestEncryptionKeyFromASecret(t *testing.T) {
	for _, c := range installations() {
		t.Run(c.name, func(t *testing.T) {
			dep := Render(t, c.params).Find("Deployment", "shelly-manager")
			env, _ := dep.Get("spec", "template", "spec", "containers", 0, "env").([]any)
			assert.Contains(t, env, secretKey("SHELLY_SECURITY_ENCRYPTION_KEY", "encryption", "encryption-key"))
			// To replace a key, or give up a lost one: the same Secret.
			assert.Contains(t, env, secretKey("SHELLY_SECURITY_ENCRYPTION_KEY_OLD", "encryption", "encryption-key-old"))
		})
	}
}

// secretKey is an environment variable that a pod takes from a Secret where the Secret holds it.
func secretKey(name, secret, key string) map[string]any {
	return map[string]any{"name": name, "valueFrom": map[string]any{
		"secretKeyRef": map[string]any{"name": secret, "key": key, "optional": true},
	}}
}

// The Compose file for working on the code is not managed: the key is a choice there, and it reaches the
// server when somebody names one, as does the old key that a replacement needs.
func TestDockerDevelopmentComposeTakesAKey(t *testing.T) {
	compose := repoFile(t, "deploy/docker-compose/docker-compose.yml")
	assert.Contains(t, compose, "- SHELLY_SECURITY_ENCRYPTION_KEY=${ENCRYPTION_KEY:-}\n")
	assert.Contains(t, compose, "- SHELLY_SECURITY_ENCRYPTION_KEY_OLD=${ENCRYPTION_KEY_OLD:-}\n")
}
