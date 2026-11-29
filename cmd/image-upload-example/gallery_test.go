package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestReadImage(t *testing.T) {
	picture := image.NewRGBA(image.Rect(0, 0, 1, 1))
	var pngImage, jpegImage, largeImage bytes.Buffer
	if err := png.Encode(&pngImage, picture); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpegImage, picture, nil); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&largeImage, image.NewGray(image.Rect(0, 0, maxImageSide+1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		data []byte
		kind string
		err  error
	}{
		{name: "PNG", data: pngImage.Bytes(), kind: "image/png"},
		{name: "JPEG", data: jpegImage.Bytes(), kind: "image/jpeg"},
		{name: "text", data: []byte("<svg/>"), err: errImageFormat},
		{name: "truncated", data: pngImage.Bytes()[:len(pngImage.Bytes())-16], err: errImageFormat},
		{name: "too wide", data: largeImage.Bytes(), err: errImageFormat},
		{name: "too many bytes", data: make([]byte, maxImageBytes+1), err: errImageSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, kind, err := readImage(bytes.NewReader(tc.data))
			if !errors.Is(err, tc.err) || kind != tc.kind {
				t.Fatalf("image = %q, %v; want %q, %v", kind, err, tc.kind, tc.err)
			}
			if tc.err == nil && !bytes.Equal(data, tc.data) {
				t.Fatal("decoded input bytes changed")
			}
		})
	}
	file, err := os.CreateTemp(t.TempDir(), "closed-image")
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readImage(file); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("read failure = %v", err)
	}
}

func TestWebOrigin(t *testing.T) {
	for value, want := range map[string]bool{
		"http://gallery.localhost:18081":   true,
		"https://gallery.example.org":      true,
		"https://":                         false,
		"file:///gallery":                  false,
		"https://gallery.example.org/":     false,
		"https://gallery.example.org?":     false,
		"https://user@gallery.example.org": false,
	} {
		if got := webOrigin(value); got != want {
			t.Errorf("webOrigin(%q) = %t; want %t", value, got, want)
		}
	}
}

func TestCommitRolledBack(t *testing.T) {
	for _, test := range []struct {
		err  error
		want bool
	}{
		{pgx.ErrTxCommitRollback, true},
		{&pgconn.PgError{Code: "23503", SeverityUnlocalized: "ERROR"}, true},
		{&pgconn.PgError{Code: "40001", Severity: "ERROR"}, true},
		{&pgconn.PgError{Code: "P0001", SeverityUnlocalized: "ERROR"}, true},
		{&pgconn.PgError{Code: "40003", SeverityUnlocalized: "ERROR"}, false},
		{&pgconn.PgError{Code: "08007", SeverityUnlocalized: "ERROR"}, false},
		{&pgconn.PgError{Code: "57P01", SeverityUnlocalized: "FATAL"}, false},
		{context.DeadlineExceeded, false},
	} {
		if got := commitRolledBack(fmt.Errorf("commit failed: %w", test.err)); got != test.want {
			t.Errorf("commitRolledBack(%v) = %t; want %t", test.err, got, test.want)
		}
	}
}
