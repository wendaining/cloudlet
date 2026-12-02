package containerpublish

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/database"
)

func stringSlice(values ...string) *[]string {
	return &values
}

func TestValidateUpdateRequestAcceptsPartialAndEmptyFields(t *testing.T) {
	tests := []struct {
		name    string
		request UpdateRequest
		wantEnv *[]string
		wantCmd *[]string
	}{
		{name: "environment only", request: UpdateRequest{Env: stringSlice("A=1", "B=2")}, wantEnv: stringSlice("A=1", "B=2")},
		{name: "command only", request: UpdateRequest{Command: stringSlice("/bin/sh", "-c", "exec app")}, wantCmd: stringSlice("/bin/sh", "-c", "exec app")},
		{name: "empty environment clears", request: UpdateRequest{Env: stringSlice()}, wantEnv: stringSlice()},
		{name: "empty command clears", request: UpdateRequest{Command: stringSlice()}, wantCmd: stringSlice()},
		{name: "both", request: UpdateRequest{Env: stringSlice("A=1"), Command: stringSlice("app")}, wantEnv: stringSlice("A=1"), wantCmd: stringSlice("app")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			prepared, err := ValidateUpdateRequest(test.request)
			if err != nil {
				t.Fatal(err)
			}
			if test.wantEnv == nil {
				if prepared.Env != nil {
					t.Fatalf("environment = %v, want omitted", prepared.Env)
				}
			} else if prepared.Env == nil || !equalStrings(*prepared.Env, *test.wantEnv) {
				t.Fatalf("environment = %v, want %v", prepared.Env, *test.wantEnv)
			}
			if test.wantCmd == nil {
				if prepared.Command != nil {
					t.Fatalf("command = %v, want omitted", prepared.Command)
				}
			} else if prepared.Command == nil || !equalStrings(*prepared.Command, *test.wantCmd) {
				t.Fatalf("command = %v, want %v", prepared.Command, *test.wantCmd)
			}
		})
	}
}

func TestValidateUpdateRequestRejectsInvalidInput(t *testing.T) {
	tooManyEnv := make([]string, 129)
	for index := range tooManyEnv {
		tooManyEnv[index] = "A" + string(rune('A'+index%26)) + "=1"
	}
	tooManyCommand := make([]string, 65)
	for index := range tooManyCommand {
		tooManyCommand[index] = "arg"
	}
	tests := []struct {
		name    string
		request UpdateRequest
	}{
		{name: "no field", request: UpdateRequest{}},
		{name: "environment without equals", request: UpdateRequest{Env: stringSlice("NOVALUE")}},
		{name: "environment empty key", request: UpdateRequest{Env: stringSlice("=value")}},
		{name: "environment invalid key", request: UpdateRequest{Env: stringSlice("1INVALID=value")}},
		{name: "environment duplicate key", request: UpdateRequest{Env: stringSlice("A=1", "A=2")}},
		{name: "environment NUL value", request: UpdateRequest{Env: stringSlice("A=1\x00")}},
		{name: "command NUL argument", request: UpdateRequest{Command: stringSlice("app", "arg\x00")}},
		{name: "too many environment entries", request: UpdateRequest{Env: &tooManyEnv}},
		{name: "too many command arguments", request: UpdateRequest{Command: &tooManyCommand}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ValidateUpdateRequest(test.request); !errors.Is(err, fs.ErrInvalid) {
				t.Fatalf("error = %v, want fs.ErrInvalid", err)
			}
		})
	}
}

func TestValidateUpdateRequestCopiesInput(t *testing.T) {
	env := []string{"A=1"}
	request := UpdateRequest{Env: &env}
	prepared, err := ValidateUpdateRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	env[0] = "A=2"
	if (*prepared.Env)[0] != "A=1" {
		t.Fatalf("prepared environment changed with the caller slice: %v", *prepared.Env)
	}
}

func TestUpdateRequestFingerprint(t *testing.T) {
	base, err := updateRequestFingerprint(UpdateRequest{Env: stringSlice("A=1")})
	if err != nil {
		t.Fatal(err)
	}
	same, err := updateRequestFingerprint(UpdateRequest{Env: stringSlice("A=1")})
	if err != nil {
		t.Fatal(err)
	}
	if base != same {
		t.Fatalf("same request produced different fingerprints: %s != %s", base, same)
	}
	different := []UpdateRequest{
		{Env: stringSlice("A=2")},
		{Command: stringSlice("app")},
		{Env: stringSlice()},
		{},
	}
	seen := map[string]struct{}{base: {}}
	for _, request := range different {
		fingerprint, err := updateRequestFingerprint(request)
		if err != nil {
			t.Fatal(err)
		}
		if _, duplicate := seen[fingerprint]; duplicate {
			t.Fatalf("request %+v reused fingerprint %s", request, fingerprint)
		}
		seen[fingerprint] = struct{}{}
	}
	if len(base) != 64 || strings.Trim(base, "0123456789abcdef") != "" {
		t.Fatalf("fingerprint %q is not a SHA-256 hex digest", base)
	}
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func TestValidateUpdateTarget(t *testing.T) {
	container := database.Container{ID: uuid.New(), State: "active"}
	running := database.ContainerExecution{State: "running"}
	tests := []struct {
		name      string
		container database.Container
		execution database.ContainerExecution
		want      error
	}{
		{name: "active without volume", container: container, execution: running},
		{name: "active with read-only volume", container: container, execution: database.ContainerExecution{State: "running", VolumeName: "volume", VolumeReadOnly: true}},
		{name: "pending", container: database.Container{ID: container.ID, State: "pending"}, execution: running, want: database.ErrContainerPublicationPending},
		{name: "stopped", container: database.Container{ID: container.ID, State: "stopped"}, execution: database.ContainerExecution{State: "stopped"}, want: ErrLifecycleState},
		{name: "failed", container: database.Container{ID: container.ID, State: "failed"}, execution: database.ContainerExecution{State: "failed"}, want: ErrLifecycleState},
		{name: "active execution stopped", container: container, execution: database.ContainerExecution{State: "stopped"}, want: ErrLifecycleState},
		{name: "active with writable volume", container: container, execution: database.ContainerExecution{State: "running", VolumeName: "volume"}, want: ErrOnlineUpdateUnsupported},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateUpdateTarget(test.container, test.execution)
			if test.want == nil {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}
