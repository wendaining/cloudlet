package workboard

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestKnowledgeReferenceLimits(t *testing.T) {
	prior := []KnowledgeReference{{EntryID: uuid.New(), Title: "甲", Body: "乙", EntryVersion: 1}}
	entry := KnowledgeEntry{ID: uuid.New(), Title: "丙", Body: strings.Repeat("核", 15997)}
	if err := validateReference(prior, entry); err != nil {
		t.Fatal("应允许合计 16000 个字符", err)
	}
	entry.Body += "对"
	if err := validateReference(prior, entry); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("未限制合计字符数", err)
	}
	entry.Body = "提交编号"
	if err := validateReference(make([]KnowledgeReference, 5), entry); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("允许引用第六条知识", err)
	}
	entry.ID = prior[0].EntryID
	if err := validateReference(prior, entry); !errors.Is(err, ErrConflict) {
		t.Fatal("重复引用同一条知识", err)
	}
	entry.ArchivedAt = new(time.Now())
	if err := validateReference(nil, entry); !errors.Is(err, ErrConflict) {
		t.Fatal("允许新增对已归档知识的引用", err)
	}
}
