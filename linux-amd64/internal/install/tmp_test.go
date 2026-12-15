// Copyright (c) 2025-2026 fei_cong(https://github.com/feicong/feicong-course)
package install

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mkTmp(t testing.TB) string {
	t.Helper()
	base := tmpBase(t)
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(base, "tc-test-")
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

func tmpBase(t testing.TB) string {
	t.Helper()
	if root := os.Getenv("CDH_TMP_ROOT"); root != "" {
		return root
	}
	if root := os.Getenv("CDH_GO_TEST_ROOT"); root != "" {
		return root
	}
	if root := findRoot(); root != "" {
		return filepath.Join(root, "output", "target", "common", "tmp")
	}
	t.Fatal("cannot locate cloud-droid-hub root for temp dir")
	return ""
}

func findRoot() string {
	var starts []string
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		starts = append(starts, filepath.Dir(file))
	}
	for _, start := range starts {
		cur, err := filepath.Abs(start)
		if err != nil {
			continue
		}
		for {
			if hasWork(cur) {
				return cur
			}
			next := filepath.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}
	return ""
}

func hasWork(dir string) bool {
	data, err := os.ReadFile(filepath.Join(dir, "go.work"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "// cloud-droid-hub" {
			return true
		}
	}
	return false
}
