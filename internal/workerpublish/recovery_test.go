package workerpublish

import (
	"testing"

	"github.com/wendaining/cloudlet/internal/operations"
)

func TestChooseWorkerRecoveryAction(t *testing.T) {
	inProgress := operations.Operation{Progress: operations.Progress{Phase: operations.Preparing, Outcome: operations.InProgress}}
	succeeded := operations.Operation{Progress: operations.Progress{Phase: operations.Finalizing, Outcome: operations.Succeeded}}
	for _, test := range []struct {
		name       string
		state      string
		hasActive  bool
		operation  operations.Operation
		wantAction workerRecoveryAction
	}{
		{name: "pending candidate with active version", state: "pending", hasActive: true, operation: inProgress, wantAction: workerRecoveryReady},
		{name: "pending first version", state: "pending", hasActive: false, operation: inProgress, wantAction: workerRecoveryActivate},
		{name: "ready publication", state: "ready", hasActive: true, operation: inProgress, wantAction: workerRecoveryFinish},
		{name: "active publication", state: "active", hasActive: true, operation: inProgress, wantAction: workerRecoveryFinish},
		{name: "failed publication", state: "failed", hasActive: true, operation: inProgress, wantAction: workerRecoveryFail},
		{name: "retired publication", state: "retired", hasActive: true, operation: inProgress, wantAction: workerRecoveryNone},
		{name: "terminal operation", state: "pending", hasActive: true, operation: succeeded, wantAction: workerRecoveryNone},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := chooseWorkerRecoveryAction(test.state, test.hasActive, test.operation); got != test.wantAction {
				t.Fatalf("chooseWorkerRecoveryAction = %d, want %d", got, test.wantAction)
			}
		})
	}
}
