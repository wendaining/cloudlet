package sitehttp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

const maxHeaderConfigBytes = 4096

var maxAgeCachePolicy = regexp.MustCompile(`^(public, max-age=[0-9]{1,7}(, immutable)?|private, max-age=[0-9]{1,7})$`)

// ResponseHeaders lists the allowed site-specific overrides for file responses.
type ResponseHeaders map[string]string

// ParseUploadedResponseHeaders enforces the size of the original HTTP header value.
func ParseUploadedResponseHeaders(raw string) (ResponseHeaders, error) {
	if len(raw) > maxHeaderConfigBytes {
		return nil, errors.New("site response header configuration exceeds 4096 bytes")
	}
	return ParseResponseHeaders(raw)
}

// ParseResponseHeaders validates the configuration independently of its JSON formatting.
func ParseResponseHeaders(raw string) (ResponseHeaders, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("site response headers must be a JSON object")
	}
	headers := make(ResponseHeaders)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, fmt.Errorf("decode site response header name: %w", err)
		}
		name, ok := key.(string)
		if !ok {
			return nil, errors.New("site response header names must be strings")
		}
		if _, exists := headers[name]; exists {
			return nil, fmt.Errorf("duplicate site response header %q", name)
		}
		var value *string
		if err := decoder.Decode(&value); err != nil {
			return nil, fmt.Errorf("decode site response header %q: %w", name, err)
		}
		if value == nil {
			return nil, fmt.Errorf("site response header %q must have a string value", name)
		}
		headers[name] = *value
	}
	if _, err := decoder.Token(); err != nil {
		return nil, fmt.Errorf("read end of site response headers: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after site response headers")
	}
	if err := headers.Validate(); err != nil {
		return nil, err
	}
	return headers, nil
}

// Validate checks header names and values supported by the static handler.
func (headers ResponseHeaders) Validate() error {
	for name, value := range headers {
		if !validResponseHeader(name, value) {
			return fmt.Errorf("unsupported site response header or value for %q", name)
		}
	}
	return nil
}

func validResponseHeader(name, value string) bool {
	if len(value) == 0 || len(value) > 2048 || value != strings.TrimSpace(value) {
		return false
	}
	for _, char := range value {
		if char < ' ' || char > '~' {
			return false
		}
	}
	switch name {
	case "Cache-Control":
		return value == "no-store" || value == "no-cache" || maxAgeCachePolicy.MatchString(value)
	case "Content-Security-Policy":
		return true
	case "Referrer-Policy":
		switch value {
		case "no-referrer", "same-origin", "origin", "strict-origin", "strict-origin-when-cross-origin":
			return true
		}
		return false
	case "X-Content-Type-Options":
		return value == "nosniff"
	case "X-Frame-Options":
		return value == "DENY" || value == "SAMEORIGIN"
	default:
		return false
	}
}
