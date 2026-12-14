package workerpublish

import (
	"strings"
	"testing"
)

func TestServiceGatewayTokenIsStableAndScoped(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	first := serviceGatewayToken(key, "instance-a", "host.docker.internal:8082")
	repeated := serviceGatewayToken(key, "instance-a", "host.docker.internal:8082")
	if first != repeated || len(first) != 64 {
		t.Fatalf("service gateway token = %q / %q", first, repeated)
	}
	for _, test := range []struct{ instance, address string }{
		{"instance-b", "host.docker.internal:8082"},
		{"instance-a", "host.docker.internal:8083"},
	} {
		if serviceGatewayToken(key, test.instance, test.address) == first {
			t.Fatalf("service gateway token did not change for %+v", test)
		}
	}
}
