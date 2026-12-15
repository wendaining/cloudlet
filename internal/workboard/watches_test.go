package workboard

import (
	"errors"
	"testing"
)

func TestWatchInput(t *testing.T) {
	for _, input := range []WatchInput{
		{Action: "watch"}, {Action: "unwatch"}, {Action: "read", ThroughEventID: new(int64(18))},
	} {
		if err := input.validate(); err != nil {
			t.Errorf("拒绝有效操作 %+v: %v", input, err)
		}
	}
	for _, input := range []WatchInput{
		{}, {Action: "update"}, {Action: "read"}, {Action: "read", ThroughEventID: new(int64(-1))},
		{Action: "read", ThroughEventID: new(int64(0))}, {Action: "watch", ThroughEventID: new(int64(1))},
		{Action: "unwatch", ThroughEventID: new(int64(1))},
	} {
		if err := input.validate(); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("非法操作 %+v: %v", input, err)
		}
	}
}
