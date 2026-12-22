package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDriverArgs(t *testing.T) {
	root := mkTmp(t)
	llvm := filepath.Join(root, "native llvm")
	if err := safeDir(filepath.Join(llvm, "bin")); err != nil {
		t.Fatal(err)
	}
	// A native script records the actual argument vector; no target program runs.
	if err := writeText(filepath.Join(llvm, "bin", "clang"), "#!/bin/sh\nprintf '%s\\n' \"$@\"\n", 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "cross")
	sysroot := filepath.Join(root, "target sysroot")
	if err := config(dest, llvm, sysroot); err != nil {
		t.Fatal(err)
	}
	for _, tool := range []string{"clang", "clang++"} {
		for _, phase := range []string{"", "-c", "-E", "-fsyntax-only"} {
			args := []string{"file name.cc", "-o", "test app"}
			if phase != "" {
				args = append(args, phase)
			}
			got, err := exec.Command(filepath.Join(dest, "bin", tool), args...).Output()
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"--target=aarch64-linux-gnu", "--sysroot=" + sysroot, "--gcc-toolchain=" + sysroot + "/usr"}
			if tool == "clang++" {
				want = append(want, "--driver-mode=g++", "--stdlib=libstdc++")
			}
			if phase == "" {
				want = append(want, "--rtlib=libgcc", "--unwindlib=libgcc", "--ld-path="+llvm+"/bin/ld.lld")
			}
			want = append(want, args...)
			if string(got) != strings.Join(want, "\n")+"\n" {
				t.Fatalf("unexpected driver arguments: %q", got)
			}
		}
	}
}

func TestNoReplace(t *testing.T) {
	root := mkTmp(t)
	dest := filepath.Join(root, "existing")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := config(dest, filepath.Join(root, "llvm"), filepath.Join(root, "sysroot")); err == nil {
		t.Fatal("existing destination was replaced")
	}
	after, err := os.Stat(dest)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("existing directory identity changed")
	}
}

func TestBadCopy(t *testing.T) {
	file := filepath.Join(mkTmp(t), "data")
	if err := writeData(file, bytes.NewBufferString("bad"), 4, 0o644, sha256.Sum256([]byte("good"))); err == nil {
		t.Fatal("mismatched content was accepted")
	}
}

func TestPkgCfgReal(t *testing.T) {
	root := mkTmp(t)
	llvm := filepath.Join(root, "llvm")
	if err := safeDir(filepath.Join(llvm, "bin")); err != nil {
		t.Fatal(err)
	}
	realPC := filepath.Join(root, "host-pkg-config")
	stub := "#!/bin/sh\nprintf 'sys=%s\\nlib=%s\\npath=%s\\nargs=%s\\n' \"$PKG_CONFIG_SYSROOT_DIR\" \"$PKG_CONFIG_LIBDIR\" \"${PKG_CONFIG_PATH:-}\" \"$*\"\n"
	if err := writeText(realPC, stub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PKG_CONFIG_REAL", realPC)
	dest := filepath.Join(root, "cross")
	sysroot := filepath.Join(root, "sysroot")
	if err := config(dest, llvm, sysroot); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(dest, "bin", "pkg-config"), "--libs", "glib-2.0")
	cmd.Env = append(os.Environ(), "PKG_CONFIG_PATH=/should/be/unset")
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pkg-config wrapper failed: %v\n%s", err, got)
	}
	out := string(got)
	if !strings.Contains(out, "sys="+sysroot+"\n") ||
		!strings.Contains(out, "path=\n") ||
		!strings.Contains(out, "args=--libs glib-2.0\n") {
		t.Fatalf("unexpected pkg-config output:\n%s", out)
	}
}

func TestPkgCfgQuote(t *testing.T) {
	root := mkTmp(t)
	llvm := filepath.Join(root, "llvm")
	if err := safeDir(filepath.Join(llvm, "bin")); err != nil {
		t.Fatal(err)
	}
	realPC := filepath.Join(root, "host $pc tool")
	stub := "#!/bin/sh\nprintf 'quoted-ok:%s\\n' \"$*\"\n"
	if err := writeText(realPC, stub, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PKG_CONFIG_REAL", realPC)
	dest := filepath.Join(root, "cross")
	sysroot := filepath.Join(root, "sysroot")
	if err := config(dest, llvm, sysroot); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(dest, "bin", "pkg-config"), "--modversion", "glib-2.0")
	cmd.Env = append(os.Environ(), "PKG_CONFIG_REAL=")
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("quoted pkg-config wrapper failed: %v\n%s", err, got)
	}
	if strings.TrimSpace(string(got)) != "quoted-ok:--modversion glib-2.0" {
		t.Fatalf("unexpected quoted pkg-config output: %q", string(got))
	}
}
