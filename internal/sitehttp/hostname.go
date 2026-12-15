package sitehttp

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

var hostnameLabel = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// PublicationHostname canonicalizes the DNS name used for a static site route.
func PublicationHostname(value string) (string, error) {
	if len(value) > 254 {
		return "", fmt.Errorf("static site hostname exceeds its size limit: %w", fs.ErrInvalid)
	}
	host := strings.TrimSuffix(value, ".")
	if len(host) > 253 {
		return "", fmt.Errorf("static site hostname exceeds its size limit: %w", fs.ErrInvalid)
	}
	for label := range strings.SplitSeq(host, ".") {
		if !hostnameLabel.MatchString(label) {
			return "", fmt.Errorf("invalid static site hostname %q: %w", value, fs.ErrInvalid)
		}
	}
	return strings.ToLower(host), nil
}

// PreviewHostname requires one DNS label under the local-only localhost domain.
func PreviewHostname(value string) (string, error) {
	host, err := PublicationHostname(value)
	if err != nil {
		return "", fmt.Errorf("preview host must be NAME.localhost: %w", err)
	}
	if _, suffix, ok := strings.Cut(host, "."); !ok || suffix != "localhost" {
		return "", fmt.Errorf("preview host must be NAME.localhost: %w", fs.ErrInvalid)
	}
	return host, nil
}
