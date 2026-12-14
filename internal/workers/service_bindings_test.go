package workers

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/wendaining/cloudlet/internal/durableobjects"
)

const testServiceToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestPrepareServiceBindings(t *testing.T) {
	bindings := []ServiceBinding{{
		Name:           "BACKEND",
		TargetHost:     "backend.localhost",
		GatewayAddress: "host.docker.internal:8082",
		GatewayToken:   testServiceToken,
	}}
	prepared, err := PrepareModuleWithBindings([]byte("export default {};"), "2026-10-12", nil, nil, nil, bindings)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		`(name = "service-binding-0", external = (address = "host.docker.internal:8082", http = (injectRequestHeaders = [(name = "Host", value = "backend.localhost"), (name = "X-Cloudlet-Service-Token", value = "` + testServiceToken + `")])))`,
		`(name = "BACKEND", service = "service-binding-0")`,
	} {
		if !bytes.Contains(prepared.Config, []byte(expected)) {
			t.Fatalf("runtime config does not contain %q:\n%s", expected, prepared.Config)
		}
		if !bytes.Contains(preflightConfig(prepared.CompatibilityDate, prepared.CompatibilityFlags, prepared.Environment, prepared.ServiceBindings), []byte(expected)) {
			t.Fatalf("preflight config does not contain %q", expected)
		}
	}
	if len(prepared.ServiceBindings) != 1 || prepared.ServiceBindings[0] != bindings[0] {
		t.Fatalf("prepared service bindings = %+v", prepared.ServiceBindings)
	}
}

func TestServiceBindingValidation(t *testing.T) {
	valid := ServiceBinding{
		Name:           "BACKEND",
		TargetHost:     "backend.localhost",
		GatewayAddress: "host.docker.internal:8082",
		GatewayToken:   testServiceToken,
	}
	namespace := durableobjects.Namespace{ID: uuid.New(), ClassName: "Object", Bindings: []string{"OBJECT"}}
	if err := validateServiceBindings([]EnvironmentBinding{{Name: "MODE", Value: "test"}}, []durableobjects.Namespace{namespace}, []ServiceBinding{valid}); err != nil {
		t.Fatal(err)
	}
	many := make([]ServiceBinding, MaxServiceBindings+1)
	for _, test := range []struct {
		name    string
		values  []ServiceBinding
		env     []EnvironmentBinding
		objects []durableobjects.Namespace
	}{
		{"too many", many, nil, nil},
		{"invalid name", []ServiceBinding{{Name: "1INVALID"}}, nil, nil},
		{"duplicate", []ServiceBinding{valid, valid}, nil, nil},
		{"environment conflict", []ServiceBinding{valid}, []EnvironmentBinding{{Name: "BACKEND"}}, nil},
		{"durable object conflict", []ServiceBinding{{Name: "OBJECT"}}, nil, []durableobjects.Namespace{namespace}},
		{"invalid target host", []ServiceBinding{{Name: "BACKEND", TargetHost: "bad/host", GatewayAddress: valid.GatewayAddress, GatewayToken: valid.GatewayToken}}, nil, nil},
		{"invalid gateway", []ServiceBinding{{Name: "BACKEND", TargetHost: valid.TargetHost, GatewayAddress: "host.docker.internal", GatewayToken: valid.GatewayToken}}, nil, nil},
		{"invalid token", []ServiceBinding{{Name: "BACKEND", TargetHost: valid.TargetHost, GatewayAddress: valid.GatewayAddress, GatewayToken: strings.Repeat("z", 64)}}, nil, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := validateServiceBindings(test.env, test.objects, test.values); err == nil {
				t.Fatalf("accepted invalid binding %+v", test.values)
			}
		})
	}
	if err := validateServiceBindings(nil, nil, []ServiceBinding{valid}); err != nil {
		t.Fatal(fmt.Errorf("valid binding rejected: %w", err))
	}
}
