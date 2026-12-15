package client

import "testing"

func TestAgentEndpoint(t *testing.T) {
	for _, endpoint := range []string{"https://cloudlet.dev", "http://127.0.0.1:8080", "http://localhost", "http://[::1]", "http://localhost.example.org", "http://192.168.1.100"} {
		api, err := New(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		wantSecure := endpoint != "http://localhost.example.org" && endpoint != "http://192.168.1.100"
		if (api.CheckAgentEndpoint() == nil) != wantSecure {
			t.Errorf("endpoint %s", endpoint)
		}
	}
}
