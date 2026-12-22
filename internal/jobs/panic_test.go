package jobs

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPanicInAJobIsAFailedResult(t *testing.T) {
	job := NewRegistry().Start("export", "x", func(context.Context, *Job) Result { panic("boom") })
	select {
	case <-job.finished:
	case <-time.After(5 * time.Second):
		t.Fatal("job never finished")
	}
	if job.result.ExitCode == 0 || !strings.Contains(job.result.Message, "boom") {
		t.Fatalf("result %+v", job.result)
	}
}
