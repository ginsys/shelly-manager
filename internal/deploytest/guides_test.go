package deploytest

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
			body := unindent(block)
			for _, doc := range Documents(t, body) {
				// A patch of the key's Secret is no parameter: it holds the two entries that the server takes.
				if entries, patch := doc.Get("stringData").(map[string]any); patch && doc.Kind() == "" {
					assert.ElementsMatch(t, []string{"encryption-key", "encryption-key-old"},
						slices.Collect(maps.Keys(entries)), "%s", name)
					continue
				}
				// Lines for the restore Job are no parameter. test/cluster holds them to what the cluster run does.
				if _, job := doc.Get("command").([]any); job && doc.Kind() == "" {
					continue
				}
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

// The smallest installation is accepted as printed, with nothing added.
func TestGuideSmallestInstallation(t *testing.T) {
	_, after, found := strings.Cut(guide(t, "kubernetes.md"), "Its parameters are these, and nothing else:")
	require.True(t, found, "the guide no longer names its smallest installation")
	block := yamlBlock.FindStringSubmatch(after)
	require.NotNil(t, block)
	docs := Documents(t, unindent(block))
	require.Len(t, docs, 1)
	_, stderr, err := resourceSet(t, Namespace, docs[0])
	assert.NoError(t, err, stderr)
}

// unindent is the text of a yamlBlock match without the indentation of its fence.
func unindent(block []string) []byte {
	return []byte(regexp.MustCompile(`(?m)^`+block[1]).ReplaceAllString(block[2], ""))
}
