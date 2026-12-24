package deploytest

import (
	"os"
	"path/filepath"
	"testing"
)

// RestoreJob is the Job in restore-job.yaml, which an administrator applies by hand.
func RestoreJob(t testing.TB) Object {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(Dir(), "restore-job.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	objects := Documents(t, data)
	if len(objects) != 1 || objects[0].Kind() != "Job" {
		t.Fatalf("restore-job.yaml holds %d objects, want one Job", len(objects))
	}
	return objects[0]
}
