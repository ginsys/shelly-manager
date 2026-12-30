package version

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDockerBuildTakesTestRunsOfPushesHere pins that a Test run starts the image build only for
// pushes to main of this repository. The trigger in docker-build.yml holds the branch name, this
// condition holds the event and the repository. A manual start and a release call pass it.
func TestDockerBuildTakesTestRunsOfPushesHere(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "docker-build.yml"))
	if err != nil {
		t.Fatal(err)
	}
	const want = "    if: ${{ github.event_name != 'workflow_run' || " +
		"github.event.workflow_run.event == 'push' && " +
		"github.event.workflow_run.head_repository.full_name == github.repository }}"
	// The condition sits on the first job; the build job needs that job, so it is skipped with it.
	first, build, found := strings.Cut(string(raw), "\n  build-and-push:\n")
	if !found {
		t.Fatal("no build-and-push job")
	}
	_, first, found = strings.Cut(first, "\n  filter-changes:\n")
	if !found {
		t.Fatal("no filter-changes job")
	}
	if !strings.Contains(first, "\n"+want+"\n") {
		t.Errorf("filter-changes lacks the line %q", want)
	}
	if !strings.Contains(build, "\n    needs: [filter-changes]\n") {
		t.Error("build-and-push no longer needs filter-changes")
	}
}
