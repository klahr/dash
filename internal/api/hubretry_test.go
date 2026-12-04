package api

import (
	"testing"

	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/model"
)

// The hub sending back a task that waits for a retry gives the retry its
// place: the runner's queue may start it now. Whether the hub queues
// retries at all is kept from what it says each time.
func TestHubResendStartsAWaitingRetry(t *testing.T) {
	x := model.Todo{Status: model.StatusQueued, Retry: true, HubRetries: true, AutoFixes: 1}
	applyHubResend(&x, dispatch.Task{Retries: true}, "claude", false, nil)
	if x.Retry || !x.HubRetries || x.Status != model.StatusQueued || x.AutoFixes != 1 {
		t.Fatalf("after the hub sent it again: %+v", x)
	}

	old := model.Todo{Status: model.StatusQueued, HubRetries: true}
	applyHubResend(&old, dispatch.Task{}, "claude", false, nil) // an older hub
	if old.HubRetries {
		t.Error("an older hub's task still waits for the hub to send its retries")
	}
}
