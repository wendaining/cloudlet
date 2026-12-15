package client

import "testing"

func TestPreviewRootURL(t *testing.T) {
	const host = "review.localhost"
	for _, raw := range []string{"http://review.localhost:8081/", "https://review.localhost/"} {
		if link, err := previewRootURL(host, raw); err != nil || link != raw {
			t.Errorf("preview root %q = %q, %v", raw, link, err)
		}
	}
	for _, raw := range []string{
		"", "http://review.localhost:bad/", "https://example.org/", "http://other.localhost/",
		"http://review.localhost.example.org/", "ftp://review.localhost/", "//review.localhost/",
		"https://user@review.localhost/", "http://review.localhost/path", "http://review.localhost/?page=2",
		"http://review.localhost/#version", "http://review.localhost/%2F",
	} {
		if link, err := previewRootURL(host, raw); err == nil || link != "" {
			t.Errorf("accepted preview root %q", raw)
		}
	}
}
