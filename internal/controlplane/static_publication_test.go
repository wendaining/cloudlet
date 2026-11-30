package controlplane

import (
	"strings"
	"testing"
)

func TestDecodeStaticSiteHostname(t *testing.T) {
	raw := `{"hostname":"site.localhost"}`
	host, err := decodeStaticSiteHostname(strings.NewReader(raw))
	if err != nil || host != "site.localhost" {
		t.Fatalf("hostname = %q (%v)", host, err)
	}
	for _, invalid := range []string{
		`{"hostname":1}`,
		`{"hostname":"site.localhost","other":true}`,
		raw + "{}",
	} {
		if _, err := decodeStaticSiteHostname(strings.NewReader(invalid)); err == nil {
			t.Errorf("decoded invalid hostname request: %s", invalid)
		}
	}
}
