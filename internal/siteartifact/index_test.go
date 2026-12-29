package siteartifact_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/wendaining/cloudlet/internal/siteartifact"
)

func TestReadIndex(t *testing.T) {
	read := func(input []byte) ([]byte, error) {
		return siteartifact.ReadIndex(bytes.NewReader(input), fmt.Sprintf("%x", sha256.Sum256(input)))
	}
	page := entry{name: "index.html", body: strings.Repeat("a", 2<<20), method: zip.Deflate}
	data := makeZIP(t, []entry{page})
	got, err := read(data)
	if err != nil || string(got) != page.body {
		t.Fatal("未能读取限制内的 HTML 文件", err)
	}
	if _, err := siteartifact.ReadIndex(bytes.NewReader(data), fmt.Sprintf("%x", sha256.Sum256(got))); err == nil {
		t.Fatal("允许未通过归档摘要校验的文件")
	}
	if _, err := read(got); err == nil {
		t.Fatal("允许直接读取未打包的页面")
	}
	for _, tc := range []struct {
		name  string
		files []entry
	}{
		{"missing", nil},
		{"nested", []entry{{name: "files/index.html", body: "content"}}},
		{"symlink", []entry{{name: "index.html", body: "source", mode: fs.ModeSymlink}}},
		{"extra", []entry{page, {name: "additional.txt", body: "extra"}}},
		{"empty", []entry{{name: "index.html"}}},
		{"invalid UTF-8", []entry{{name: "index.html", body: "\xff"}}},
		{"expanded size", []entry{{name: "index.html", body: page.body + "a", method: zip.Deflate}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := read(makeZIP(t, tc.files)); err == nil {
				t.Fatal("允许读取无效单页归档")
			}
		})
	}
}

func TestReadHomepage(t *testing.T) {
	index := entry{name: "index.html", body: "<h1>发布记录</h1>"}
	asset := entry{name: "help/index.html", body: "帮助"}
	read := func(files ...entry) ([]byte, error) {
		archive := makeZIP(t, files)
		return siteartifact.ReadHomepage(bytes.NewReader(archive), fmt.Sprintf("%x", sha256.Sum256(archive)))
	}
	if body, err := read(asset, index); err != nil || string(body) != index.body {
		t.Fatalf("读取站点根目录的首页: %q, %v", body, err)
	}
	for _, files := range [][]entry{{index, index}, {asset}, {{name: "index.html", mode: fs.ModeSymlink}}} {
		if _, err := read(files...); err == nil {
			t.Fatal("允许没有唯一首页的归档")
		}
	}
}
