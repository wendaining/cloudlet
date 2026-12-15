package controlplane

import (
	"strings"
	"testing"
	"time"
)

func TestDecodeStaticSiteSwitch(t *testing.T) {
	request, err := decodeStaticSiteSwitch(strings.NewReader(`{"expected_revision":"2026-11-26T12:00:00.123456Z"}`))
	if want := time.Date(2026, 11, 26, 12, 0, 0, 123456000, time.UTC); err != nil || !request.ExpectedRevision.Equal(want) || request.ExpectedSingleHostname != "" {
		t.Fatalf("request = %+v, err = %v, want revision %s", request, err, want)
	}
	withHost, err := decodeStaticSiteSwitch(strings.NewReader(`{"expected_revision":"2026-11-26T12:00:00.123456Z","expected_single_hostname":"Demo.Localhost."}`))
	if err != nil || !request.ExpectedRevision.Equal(withHost.ExpectedRevision) || withHost.ExpectedSingleHostname != "demo.localhost" {
		t.Fatalf("expected a single host condition, got %+v, %v", withHost, err)
	}

	for _, body := range []string{
		"",
		"null",
		"{}",
		`{"expected_revision":null}`,
		`{"expected_revision":"0001-01-01T00:00:00Z"}`,
		`{"expected_revision":"yesterday"}`,
		`{"expected_revision":"2026-11-26T12:00:00Z","hostname":"other.localhost"}`,
		`{"expected_revision":"2026-11-26T12:00:00Z","expected_single_hostname":""}`,
		`{"expected_revision":"2026-11-26T12:00:00Z","expected_single_hostname":"demo.localhost:80"}`,
		`{"expected_revision":"2026-11-26T12:00:00Z"} {}`,
	} {
		t.Run(body, func(t *testing.T) {
			if _, err := decodeStaticSiteSwitch(strings.NewReader(body)); err == nil {
				t.Fatal("accepted invalid activation request")
			}
		})
	}
}
