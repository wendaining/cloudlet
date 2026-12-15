//go:build integration

package workerpublish_test

import (
	"fmt"
	"net"
	"testing"
)

func freeServiceGatewayAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("host.docker.internal:%d", port)
}
