package evolution

import (
	"bytes"
	"strings"
	"unicode/utf8"
)

type cappedOutput struct {
	limit     int
	data      bytes.Buffer
	truncated bool
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	size := min(len(p), w.limit-w.data.Len())
	if size < len(p) {
		w.truncated = true
	}
	if _, err := w.data.Write(p[:size]); err != nil {
		return 0, err
	}
	return len(p), nil
}
func (w *cappedOutput) text() (string, bool) {
	body := strings.ToValidUTF8(strings.ReplaceAll(w.data.String(), "\x00", "�"), "�")
	if len(body) <= w.limit {
		return body, w.truncated
	}
	cut := body[:w.limit]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut, true
}
