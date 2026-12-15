// Copyright (c) 2025-2026 fei_cong(https://github.com/feicong/feicong-course)
package version_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	workpath "github.com/cloud-droid-hub/cloud-droid-build/work"
)

func TestMain(m *testing.M) { os.Exit(workpath.Run(m)) }

func mkTmp(t testing.TB) string {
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
