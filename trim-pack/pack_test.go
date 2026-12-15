// Copyright (c) 2025-2026 fei_cong(https://github.com/feicong/feicong-course)
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	workpath "github.com/cloud-droid-hub/cloud-droid-build/work"
)

func TestMain(m *testing.M) { os.Exit(workpath.Run(m)) }

func testDir(t *testing.T) string {
	t.Helper()
	if root := os.Getenv("CDH_GO_TEST_ROOT"); root != "" {
		if base, err := workpath.Base(); err == nil {
			if scope, err := workpath.Scope(base); err == nil {
				want := filepath.Join(scope, "tmp") + string(os.PathSeparator)
				if strings.HasPrefix(root, want) {
					dir, err := os.MkdirTemp(root, "case-")
					if err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(dir, 0o755); err != nil {
						_ = os.RemoveAll(dir)
						t.Fatal(err)
					}
					t.Cleanup(func() {
						if err := os.RemoveAll(dir); err != nil {
							_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
								if e == nil && d.IsDir() {
									_ = os.Chmod(p, 0o755)
								}
								return nil
							})
							if err := os.RemoveAll(dir); err != nil {
								t.Errorf("remove temp dir: %v", err)
							}
						}
					})
					return dir
				}
			}
		}
	}
	dir, clean, err := workpath.MkdirTemp("case-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := clean(); err != nil {
			_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
				if e == nil && d.IsDir() {
					_ = os.Chmod(p, 0o755)
				}
				return nil
			})
			if err := clean(); err != nil {
				t.Errorf("remove temp dir: %v", err)
			}
		}
	})
	return dir
}

func makeSource(t *testing.T, dir string) input {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, item := range []struct{ name, body string }{
		{"up/bin/tool", "original program"}, {"up/LICENSE", "original license"},
		{"up/doc/unused", "unused manual"},
	} {
		wr, err := zw.Create(item.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(wr, item.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "source.zip"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return input{Name: "source.zip", SHA256: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), Kind: "zip", Prefix: "up",
		Rules: []rule{{From: "bin", To: "bin", Tree: true, Exec: true}, {From: "LICENSE", To: "LICENSE"}}}
}

func readFiles(t *testing.T, dest string) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join(dest, "payload.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			data, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			files[h.Name] = string(data)
		}
	}
	return files
}

func TestReplay(t *testing.T) {
	dir := testDir(t)
	in := makeSource(t, dir)
	plan := spec{Host: "darwin-arm64", Comp: "sample", Prefix: "sample", Inputs: []input{in}}
	for _, name := range []string{"one", "two"} {
		if err := generate(context.Background(), plan, dir, filepath.Join(dir, name), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{"sample/bin/tool": "original program", "sample/LICENSE": "original license"}
	if got := readFiles(t, filepath.Join(dir, "one")); !reflect.DeepEqual(got, want) {
		t.Fatalf("生成文件=%v want=%v", got, want)
	}
	for _, name := range []string{"payload.tar.gz", "payload.tar.gz.part-000", "report.json"} {
		one, err := os.ReadFile(filepath.Join(dir, "one", name))
		if err != nil {
			t.Fatal(err)
		}
		two, err := os.ReadFile(filepath.Join(dir, "two", name))
		if err != nil || !bytes.Equal(one, two) {
			t.Fatalf("重放%s不同：%v", name, err)
		}
	}
}
