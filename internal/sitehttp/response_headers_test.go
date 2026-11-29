package sitehttp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseResponseHeaders(t *testing.T) {
	valid := `{"Cache-Control":"public, max-age=60, immutable","Content-Security-Policy":"default-src 'self'","Referrer-Policy":"no-referrer","X-Content-Type-Options":"nosniff","X-Frame-Options":"DENY"}`
	headers, err := ParseResponseHeaders(valid)
	if err != nil || len(headers) != 5 || headers["Cache-Control"] != "public, max-age=60, immutable" {
		t.Fatalf("response headers = %v (%v)", headers, err)
	}
	for _, raw := range []string{
		"", "null", "[]", "{}", "{} {}",
		`{"cache-control":"no-store"}`, `{"Set-Cookie":"key=value"}`,
		`{"Cache-Control":"no-store","Cache-Control":"no-cache"}`,
		`{"Cache-Control":"max-age=forever"}`, `{"X-Frame-Options":"ALLOWALL"}`,
		`{"X-Content-Type-Options":"sniff"}`, `{"Referrer-Policy":"unsafe-url"}`,
		`{"Referrer-Policy":null}`, `{"Cache-Control":30}`,
		`{"Content-Security-Policy":"x\r\ny"}`,
	} {
		_, err := ParseResponseHeaders(raw)
		if (err != nil) != (raw != "{}") {
			t.Errorf("ParseResponseHeaders(%q) error = %v", raw, err)
		}
	}
}

func TestParseUploadedResponseHeadersSize(t *testing.T) {
	atLimit := "{" + strings.Repeat(" ", maxHeaderConfigBytes-2) + "}"
	if _, err := ParseUploadedResponseHeaders(atLimit); err != nil {
		t.Fatalf("upload at the limit: %v", err)
	}
	overLimit := " " + atLimit
	if _, err := ParseUploadedResponseHeaders(overLimit); err == nil {
		t.Fatal("oversized upload was accepted")
	}
	if _, err := ParseResponseHeaders(overLimit); err != nil {
		t.Fatalf("formatting of stored configuration affected validation: %v", err)
	}
}

func TestSiteSpecificResponseHeaders(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "index.html"), []byte("<p>home</p>"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := ResponseHeaders{
		"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
		"Content-Security-Policy": "default-src 'self'", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY",
	}
	handler, err := NewWithOptions(os.DirFS(directory), Options{ResponseHeaders: want})
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, "/", nil))
		if response.Code != http.StatusOK || response.Header().Get("ETag") == "" {
			t.Fatalf("%s header response: %d %v", method, response.Code, response.Header())
		}
		for name, value := range want {
			if got := response.Header().Get(name); got != value {
				t.Errorf("%s header %s = %q, want %q", method, name, got, value)
			}
		}
	}
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/", nil))
	conditional := httptest.NewRequest(http.MethodGet, "/", nil)
	conditional.Header.Set("If-None-Match", first.Header().Get("ETag"))
	notModified := httptest.NewRecorder()
	handler.ServeHTTP(notModified, conditional)
	if notModified.Code != http.StatusNotModified || notModified.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("conditional file response: %d %v", notModified.Code, notModified.Header())
	}

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/missing.css", nil))
	if response.Code != http.StatusNotFound || response.Header().Get("Cache-Control") != "" {
		t.Fatalf("missing asset response: %d %v", response.Code, response.Header())
	}
}
