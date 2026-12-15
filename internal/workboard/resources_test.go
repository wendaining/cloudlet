package workboard

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestResourceReferences(t *testing.T) {
	value := uuid.NewString()
	for _, kind := range []string{"container", "browser", "file"} {
		got, err := canonicalResource(kind, strings.ToUpper(value), false)
		if err != nil || got != value {
			t.Fatal(kind, got, err)
		}
		if _, err := canonicalResource(kind, "../../project", false); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s accepted a filesystem path", kind)
		}
	}
	for _, kind := range []string{"file", "postgres", "unknown"} {
		if _, err := canonicalResource(kind, value, true); !errors.Is(err, ErrInvalidInput) {
			t.Fatal("不应自动删除该类资源", kind)
		}
	}
	if _, err := canonicalResource("postgres", " ", false); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("绑定名称为空")
	}
	if name, err := canonicalResource("postgres", " reports ", false); err != nil || name != "reports" {
		t.Fatal(name, err)
	}
}
