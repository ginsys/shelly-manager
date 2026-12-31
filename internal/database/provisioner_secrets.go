package database

import (
	"encoding/json"
	"maps"
	"reflect"

	"github.com/ginsys/shelly-manager/internal/database/seal"
	"github.com/ginsys/shelly-manager/internal/redact"
)

// A task keeps the secrets of its config (a Wi-Fi password) only while it can still run. redact's rule
// says which keys name a secret.

// taskCanRun reports whether a task of this status may still be carried out.
func taskCanRun(status string) bool {
	switch status {
	case "pending", "assigned", "in_progress", "running":
		return true
	}
	return false
}

// removeSecrets replaces every secret of the task's config, in memory, with the placeholder.
func removeSecrets(task *ProvisioningTask) { redact.Mask(task.Config, redact.Placeholder) }

// removeReadableSecrets is removeSecrets for a task that ends on a lost value: a lost value stays as it
// is, it is what says that it was lost.
func removeReadableSecrets(task *ProvisioningTask) {
	lost := map[string]interface{}{}
	for name, value := range task.Config {
		if text, ok := value.(string); ok && seal.Gone(text) {
			lost[name] = text
		}
	}
	removeSecrets(task)
	maps.Copy(task.Config, lost)
}

// secretsOf says whether the config holds a secret value (held), or held one that was removed (removed).
func secretsOf(config map[string]interface{}) (held, removed bool) {
	with := func(mask *string) any {
		var tree any
		raw, err := json.Marshal(config)
		if err != nil || json.Unmarshal(raw, &tree) != nil {
			return nil
		}
		if mask != nil {
			redact.Mask(tree, *mask)
		}
		return tree
	}
	placeholder, empty := redact.Placeholder, ""
	stored := with(nil)
	held = !reflect.DeepEqual(stored, with(&placeholder))
	return held, !held && !reflect.DeepEqual(stored, with(&empty))
}
