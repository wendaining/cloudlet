package workboard

import (
	"errors"
	"strings"
	"testing"
)

func TestArchiveBoundaries(t *testing.T) {
	for _, file := range []string{"../index.html", ".env", "ssl/private.key", "a/.git/config", "/root/index.html", "a/../b"} {
		if err := (Archive{Files: map[string]string{file: "content"}}).Validate(); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("允许归档 %s", file)
		}
	}
	if err := (Archive{Diff: strings.Repeat("x", MaxArchive+1)}).Validate(); err == nil {
		t.Fatal("允许超大归档")
	}
	if err := (Archive{Files: map[string]string{"public/index.html": "<h1>投票</h1>"}}).Validate(); err != nil {
		t.Fatal(err)
	}
}
