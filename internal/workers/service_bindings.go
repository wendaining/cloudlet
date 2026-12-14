package workers

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/wendaining/cloudlet/internal/durableobjects"
)

const (
	// MaxServiceBindings limits the service references declared by one Worker.
	MaxServiceBindings = 64
	// ServiceTokenHeader authenticates requests sent by platform-compiled
	// service bindings to the internal Gateway listener.
	ServiceTokenHeader = "X-Cloudlet-Service-Token"
)

var gatewayTokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ServiceBinding compiles one logical Worker reference into a workerd service
// that forwards through the platform Gateway with a fixed target hostname.
type ServiceBinding struct {
	Name           string
	TargetHost     string
	GatewayAddress string
	GatewayToken   string
}

func validateServiceBindings(environment []EnvironmentBinding, namespaces []durableobjects.Namespace, bindings []ServiceBinding) error {
	if len(bindings) > MaxServiceBindings {
		return fmt.Errorf("at most %d Worker service bindings are allowed", MaxServiceBindings)
	}
	seen := make(map[string]struct{}, len(environment)+len(bindings))
	for _, binding := range environment {
		seen[binding.Name] = struct{}{}
	}
	for _, namespace := range namespaces {
		for _, name := range namespace.Bindings {
			seen[name] = struct{}{}
		}
	}
	for _, binding := range bindings {
		if !ValidEnvironmentName(binding.Name) {
			return fmt.Errorf("invalid Worker service binding name %q", binding.Name)
		}
		if _, exists := seen[binding.Name]; exists {
			return fmt.Errorf("Worker service binding %q conflicts with another binding", binding.Name)
		}
		seen[binding.Name] = struct{}{}
		if !validBindingTargetHost(binding.TargetHost) {
			return fmt.Errorf("Worker service binding %q has invalid target host %q", binding.Name, binding.TargetHost)
		}
		host, port, err := net.SplitHostPort(binding.GatewayAddress)
		number, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || portErr != nil || number == 0 || strings.ContainsAny(binding.GatewayAddress, " \t\r\n\"'\\") {
			return fmt.Errorf("Worker service binding %q has invalid gateway address %q", binding.Name, binding.GatewayAddress)
		}
		if !gatewayTokenPattern.MatchString(binding.GatewayToken) {
			return fmt.Errorf("Worker service binding %q has invalid gateway token", binding.Name)
		}
	}
	return nil
}

func validBindingTargetHost(host string) bool {
	if host == "" || len(host) > 253 || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if unicode.IsControl(char) || strings.ContainsRune(` "'\\/:`, char) {
				return false
			}
		}
	}
	return true
}

func renderServiceEntries(bindings []ServiceBinding) []byte {
	var entries []byte
	for index, binding := range bindings {
		entries = fmt.Appendf(entries,
			`, (name = %q, external = (address = %q, http = (injectRequestHeaders = [(name = "Host", value = %q), (name = %q, value = %q)])))`,
			serviceName(index), binding.GatewayAddress, binding.TargetHost, ServiceTokenHeader, binding.GatewayToken,
		)
	}
	return entries
}

func appendServiceBindingEntries(dst []byte, bindings []ServiceBinding) []byte {
	for index, binding := range bindings {
		dst = fmt.Appendf(dst, "    (name = %q, service = %q),\n", binding.Name, serviceName(index))
	}
	return dst
}

func serviceName(index int) string {
	return "service-binding-" + strconv.Itoa(index)
}
