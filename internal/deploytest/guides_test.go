package deploytest

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// guide is the text of a guide in docs/guides.
func guide(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(Dir(), "..", "..", "docs", "guides", name))
	require.NoError(t, err)
	return string(data)
}

var yamlBlock = regexp.MustCompile("(?ms)^( *)```yaml\n(.*?)^ *```$")

// An administrator copies the examples. A whole object must fit its schema, and parameters, alone or in a
// ResourceSetInputProvider, must be accepted. An example that is no whole object is added to the smallest
// installation.
func TestGuideExamples(t *testing.T) {
	dir := schemas(t)
	rendered := 0
	for _, name := range []string{"kubernetes.md", "kubernetes-parameters.md", "kubernetes-upgrade-and-recovery.md"} {
		text := guide(t, name)
		for _, block := range yamlBlock.FindAllStringSubmatch(text, -1) {
			body := regexp.MustCompile(`(?m)^`+block[1]).ReplaceAllString(block[2], "")
			for _, doc := range Documents(t, []byte(body)) {
				params := map[string]any(nil)
				switch {
				case doc.Kind() == "ResourceSetInputProvider":
					params, _ = doc.Get("spec", "defaultValues").(map[string]any)
					require.NotEmpty(t, params, "%s: a provider without parameters", name)
				case doc.Kind() == "":
					params = minimal(doc)
				}
				if doc.Kind() != "" {
					out, err := conform(t, dir, []Object{doc})
					assert.NoError(t, err, "%s: %s", name, out)
				}
				if params != nil {
					rendered++
					_, stderr, err := resourceSet(t, Namespace, params)
					assert.NoError(t, err, "%s: %s\n%s", name, stderr, body)
				}
			}
		}
	}
	assert.GreaterOrEqual(t, rendered, 3, "examples with parameters in the guides")
}
