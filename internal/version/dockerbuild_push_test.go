package version

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestDockerBuildTakesTestRunsOfPushesHere pins that a Test run starts the image build only for
// pushes to main of this repository. The trigger in docker-build.yml holds the branch name, this
// condition holds the event and the repository. A manual start and a release call pass it.
func TestDockerBuildTakesTestRunsOfPushesHere(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "docker-build.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			If    string   `yaml:"if"`
			Needs []string `yaml:"needs"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	const want = "${{ github.event_name != 'workflow_run' || " +
		"github.event.workflow_run.event == 'push' && " +
		"github.event.workflow_run.head_repository.full_name == github.repository }}"
	// The condition sits on the first job; the build job needs that job, so it is skipped with it.
	if got := workflow.Jobs["filter-changes"].If; got != want {
		t.Errorf("the condition of filter-changes is %q, want %q", got, want)
	}
	if !slices.Contains(workflow.Jobs["build-and-push"].Needs, "filter-changes") {
		t.Error("build-and-push no longer needs filter-changes")
	}
}
