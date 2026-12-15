package sitehttp

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestPublicationHostname(t *testing.T) {
	long := strings.Repeat("a", 63)
	maxHost := strings.Repeat(long+".", 3) + strings.Repeat("a", 61)
	for _, test := range []struct{ input, want string }{
		{"EXAMPLE.localhost.", "example.localhost"},
		{"xn--bcher-kva.example", "xn--bcher-kva.example"},
		{long + ".example", long + ".example"},
		{maxHost + ".", maxHost},
		{"", ""}, {"site..example", ""}, {"-site.example", ""}, {"site-.example", ""},
		{"site.example:80", ""}, {"https://site.example", ""}, {"site.example/", ""},
		{"站点.example", ""}, {"K.example", ""}, {long + "x.example", ""}, {strings.Repeat(long+".", 4) + "a", ""},
	} {
		got, err := PublicationHostname(test.input)
		if got != test.want || (test.want == "" && !errors.Is(err, fs.ErrInvalid)) || (test.want != "" && err != nil) {
			t.Errorf("PublicationHostname(%q) = (%q, %v), want %q", test.input, got, err, test.want)
		}
	}
}

func TestPreviewHostname(t *testing.T) {
	long := strings.Repeat("a", 63)
	for _, valid := range []string{"x.localhost", "review-123.localhost", long + ".localhost"} {
		got, err := PreviewHostname(strings.ToUpper(valid) + ".")
		if err != nil || got != valid {
			t.Errorf("preview hostname %q = %q, %v", valid, got, err)
		}
	}
	for _, bad := range []string{
		"", "localhost", "127.0.0.1", "example.org", "a.localhost.example.org", "a.b.localhost",
		".localhost", "a..localhost", "a.localhost..", "a.localhost:80",
		" review.localhost", "https://a.localhost", "a.localhost/", "u@a.localhost", "a.localhost,b.localhost",
		"*.localhost", "-a.localhost", "a-.localhost", long + "z.localhost", "a_.localhost", "K.localhost",
	} {
		if got, err := PreviewHostname(bad); !errors.Is(err, fs.ErrInvalid) || got != "" {
			t.Errorf("unexpected preview hostname %q = %q, %v", bad, got, err)
		}
	}
}
