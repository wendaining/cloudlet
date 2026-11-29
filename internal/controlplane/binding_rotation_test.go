package controlplane

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDecodeBindingRotation(t *testing.T) {
	current := uuid.New()
	replacement := uuid.New()
	valid := `{"expected_secret_version_id":"` + current.String() + `","secret_version_id":"` + replacement.String() + `"}`
	request, err := decodeBindingRotation(strings.NewReader(valid))
	if err != nil || request.ExpectedSecretVersionId != current || request.SecretVersionId != replacement {
		t.Fatalf("decoded rotation: %+v (%v)", request, err)
	}
	for _, test := range []struct {
		name string
		body string
	}{
		{"missing expected version", `{"secret_version_id":"` + replacement.String() + `"}`},
		{"missing replacement", `{"expected_secret_version_id":"` + current.String() + `"}`},
		{"zero expected version", strings.Replace(valid, current.String(), uuid.Nil.String(), 1)},
		{"invalid identifier", strings.Replace(valid, current.String(), "invalid", 1)},
		{"unknown field", strings.TrimSuffix(valid, "}") + `,"password":"unexpected"}`},
		{"trailing value", valid + " {}"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := decodeBindingRotation(strings.NewReader(test.body)); err == nil {
				t.Fatal("rotation input must be rejected")
			}
		})
	}
}
