package webhook

import "testing"

func TestAllowed(t *testing.T) {
	const endpoint = "https://events.example.com/receive"
	if !Allowed(endpoint, "https://other.example.com, "+endpoint) {
		t.Fatal("listed endpoint rejected")
	}
	for _, addr := range []string{"", "http://events.example.com", "https:///path", "https://user:password@example.com", "https://example.com/#fragment", "%zz"} {
		if Allowed(addr, addr) {
			t.Errorf("accepted %q", addr)
		}
	}
	for _, addr := range []string{endpoint + "/other", endpoint + "?to=elsewhere", endpoint + ".invalid"} {
		if Allowed(addr, endpoint) {
			t.Errorf("accepted %q", addr)
		}
	}
}
