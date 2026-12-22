package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

func putAr(buf *bytes.Buffer, name string, data []byte) {
	hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n", name, 0, 0, 0, 0o100644, len(data))
	buf.WriteString(hdr)
	buf.Write(data)
	if len(data)%2 == 1 {
		buf.WriteByte('\n')
	}
}

func packComp(t *testing.T, ext string, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch ext {
	case ".tar":
		return raw
	case ".tar.gz":
		gw := gzip.NewWriter(&buf)
		if _, err := gw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := gw.Close(); err != nil {
			t.Fatal(err)
		}
	case ".tar.xz":
		xw, err := xz.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := xw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := xw.Close(); err != nil {
			t.Fatal(err)
		}
	case ".tar.zst":
		zw, err := zstd.NewWriter(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := zw.Write(raw); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		t.Fatalf("unknown ext: %s", ext)
	}
	return buf.Bytes()
}

func makeDeb(t *testing.T, ext, pkg, arch, ver string, files []sample) []byte {
	t.Helper()
	ctrl := fmt.Sprintf("Package: %s\nArchitecture: %s\nVersion: %s\n", pkg, arch, ver)
	ctrlTar := sampleTar(t, []sample{{name: "./control", kind: tar.TypeReg, data: ctrl, mode: 0o644}})
	dataTar := sampleTar(t, files)
	var buf bytes.Buffer
	buf.WriteString(arMagic)
	putAr(&buf, "debian-binary", []byte("2.0\n"))
	putAr(&buf, "control"+ext, packComp(t, ext, ctrlTar))
	putAr(&buf, "data"+ext, packComp(t, ext, dataTar))
	return buf.Bytes()
}

func TestDebPureGo(t *testing.T) {
	for _, ext := range []string{".tar", ".tar.gz", ".tar.xz", ".tar.zst"} {
		t.Run(ext, func(t *testing.T) {
			root := mkTmp(t)
			src := filepath.Join(root, "debs")
			if err := safeDir(src); err != nil {
				t.Fatal(err)
			}
			deb := makeDeb(t, ext, "libc6-dev", "arm64", "2.41-1", []sample{
				{name: "usr/include/stdio.h", kind: tar.TypeReg, data: "/* stdio */\n", mode: 0o644},
				{name: "usr/lib/aarch64-linux-gnu/crt1.o", kind: tar.TypeReg, data: "\x7fELF", mode: 0o644},
				{name: "usr/lib/aarch64-linux-gnu/libc.so", kind: tar.TypeReg, data: "GROUP ( libc.so.6 )\n", mode: 0o644},
				{name: "usr/lib/aarch64-linux-gnu/pkgconfig/glib-2.0.pc", kind: tar.TypeReg, data: "Name: GLib\n", mode: 0o644},
				{name: "usr/bin/ignored", kind: tar.TypeReg, data: "skip", mode: 0o755},
			})
			if err := os.WriteFile(filepath.Join(src, "libc6-dev.deb"), deb, 0o644); err != nil {
				t.Fatal(err)
			}
			dest := filepath.Join(root, "sysroot")
			if err := debData(src, dest, ""); err != nil {
				t.Fatalf("debData(%s) failed: %v", ext, err)
			}
			got, err := os.ReadFile(filepath.Join(dest, "usr/include/stdio.h"))
			if err != nil || string(got) != "/* stdio */\n" {
				t.Fatalf("stdio.h=%q err=%v", got, err)
			}
			// /lib/aarch64-linux-gnu alias flattened as independent regular files.
			gotCRT, err := os.ReadFile(filepath.Join(dest, "lib/aarch64-linux-gnu/crt1.o"))
			if err != nil || string(gotCRT) != "\x7fELF" {
				t.Fatalf("lib/aarch64-linux-gnu/crt1.o=%q err=%v", gotCRT, err)
			}
			if _, err := os.Lstat(filepath.Join(dest, "usr/bin/ignored")); !os.IsNotExist(err) {
				t.Fatalf("unselected usr/bin file should not be extracted")
			}
		})
	}
}

func TestDebBadArch(t *testing.T) {
	root := mkTmp(t)
	src := filepath.Join(root, "debs")
	if err := safeDir(src); err != nil {
		t.Fatal(err)
	}
	deb := makeDeb(t, ".tar.zst", "bad-pkg", "amd64", "1.0", []sample{
		{name: "usr/include/stdio.h", kind: tar.TypeReg, data: "x", mode: 0o644},
	})
	if err := os.WriteFile(filepath.Join(src, "bad.deb"), deb, 0o644); err != nil {
		t.Fatal(err)
	}
	err := debData(src, filepath.Join(root, "sysroot"), "")
	if err == nil || !strings.Contains(err.Error(), "unexpected Debian package architecture") {
		t.Fatalf("expected arch rejection, got: %v", err)
	}
}

func TestSysrootHTTP(t *testing.T) {
	root := mkTmp(t)
	// Build synthetic Ubuntu arm64 repository with all 15 seed packages + gcc-15 metadata.
	pkgFiles := map[string][]byte{}
	var idxBuf strings.Builder
	addPkg := func(name, arch, ver, deps string, files []sample) {
		raw := makeDeb(t, ".tar.zst", name, arch, ver, files)
		sum := sha256.Sum256(raw)
		rel := fmt.Sprintf("pool/main/%s/%s_%s_%s.deb", name[:1], name, ver, arch)
		pkgFiles["/"+rel] = raw
		fmt.Fprintf(&idxBuf, "Package: %s\nArchitecture: %s\nVersion: %s\n", name, arch, ver)
		if deps != "" {
			fmt.Fprintf(&idxBuf, "Depends: %s\n", deps)
		}
		fmt.Fprintf(&idxBuf, "Filename: %s\nSize: %d\nSHA256: %s\n\n", rel, len(raw), hex.EncodeToString(sum[:]))
	}
	addPkg("g++", "arm64", "4:15.2.0-1", "g++-15 (>= 15.2.0)", nil)
	addPkg("base-files", "arm64", "13.6", "", []sample{
		{name: "usr/share/common-licenses/GPL-2", kind: tar.TypeReg, data: "GPL", mode: 0o644},
	})
	addPkg("libc6-dev", "arm64", "2.41-1", "libc6 (= 2.41-1)", []sample{
		{name: "usr/include/stdio.h", kind: tar.TypeReg, data: "/* stdio */\n", mode: 0o644},
		{name: "usr/lib/aarch64-linux-gnu/crt1.o", kind: tar.TypeReg, data: "\x7fELF", mode: 0o644},
		{name: "usr/lib/aarch64-linux-gnu/libc.so", kind: tar.TypeReg, data: "GROUP ( libc.so.6 )\n", mode: 0o644},
	})
	addPkg("libc6", "arm64", "2.41-1", "", []sample{
		{name: "usr/lib/aarch64-linux-gnu/libc.so.6", kind: tar.TypeReg, data: "\x7fELFlibc", mode: 0o644},
	})
	addPkg("libglib2.0-dev", "arm64", "2.84-1", "", []sample{
		{name: "usr/lib/aarch64-linux-gnu/pkgconfig/glib-2.0.pc", kind: tar.TypeReg, data: "Name: GLib\n", mode: 0o644},
	})
	for _, extra := range []string{
		"libgcc-15-dev", "libstdc++-15-dev", "zlib1g-dev", "libfdt-dev", "liblzma-dev",
		"libdrm-dev", "libdrm-intel1", "libegl-dev", "libepoxy-dev", "libgbm-dev",
		"libva-dev", "libvulkan-dev",
	} {
		addPkg(extra, "arm64", "1.0-1", "", []sample{
			{name: "usr/share/doc/" + extra + "/copyright", kind: tar.TypeReg, data: "MIT\n", mode: 0o644},
		})
	}
	mainXZ := packComp(t, ".tar.xz", []byte(idxBuf.String()))
	univXZ := packComp(t, ".tar.xz", []byte(""))
	mainSum := sha256.Sum256(mainXZ)
	univSum := sha256.Sum256(univXZ)
	relBody := fmt.Sprintf("Suite: resolute\nSHA256:\n %s %d main/binary-arm64/Packages.xz\n %s %d universe/binary-arm64/Packages.xz\n",
		hex.EncodeToString(mainSum[:]), len(mainXZ), hex.EncodeToString(univSum[:]), len(univXZ))

	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/dists/resolute/Release":
			_, _ = w.Write([]byte(relBody))
		case "/dists/resolute/main/binary-arm64/Packages.xz":
			_, _ = w.Write(mainXZ)
		case "/dists/resolute/universe/binary-arm64/Packages.xz":
			_, _ = w.Write(univXZ)
		default:
			if raw, ok := pkgFiles[r.URL.Path]; ok {
				_, _ = w.Write(raw)
				return
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dest := filepath.Join(root, "arm64-sysroot")
	cache := filepath.Join(root, "arm64-cache")
	opt := sysOpt{dest: dest, mirror: srv.URL, cache: cache, suite: "resolute", client: srv.Client()}
	if err := sysrootRun(opt); err != nil {
		t.Fatalf("sysrootRun failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "usr/lib/aarch64-linux-gnu/libc.so.6")); err != nil {
		t.Fatalf("transitive dep libc6 missing: %v", err)
	}
	if _, err := os.Stat(dest + ".digest"); err != nil {
		t.Fatalf("digest marker missing: %v", err)
	}
	beforeHits := hits.Load()
	if err := sysrootRun(opt); err != nil {
		t.Fatalf("cached sysrootRun failed: %v", err)
	}
	if hits.Load() != beforeHits {
		t.Fatalf("cached sysrootRun made unexpected HTTP hits: %d -> %d", beforeHits, hits.Load())
	}

	// Stale/missing digest must atomically replace existing dest without --force.
	staleFile := filepath.Join(dest, "stale-marker.txt")
	if err := os.WriteFile(staleFile, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest+".digest", []byte("recipe=stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := sysrootRun(opt); err != nil {
		t.Fatalf("stale dest replacement failed without --force: %v", err)
	}
	if _, err := os.Lstat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("stale file survived replacement: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "usr/lib/aarch64-linux-gnu/libc.so.6")); err != nil {
		t.Fatalf("replaced sysroot missing libc.so.6: %v", err)
	}
}

func TestVerCmp(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0", "1.0", 0},
		{"1:1.0", "2.0", 1},
		{"1.0~rc1", "1.0", -1},
		{"1.10", "1.2", 1},
		{"2.4.134-3~ubuntu0.26.04.1", "2.4.134-2", 1},
		{"2.43-2ubuntu2.8", "2.43-2ubuntu2.7", 1},
		{"1.0-1", "1.0-1ubuntu1", -1},
	}
	for _, tc := range cases {
		if got := verCmp(tc.a, tc.b); got != tc.want {
			t.Fatalf("verCmp(%q, %q)=%d want=%d", tc.a, tc.b, got, tc.want)
		}
	}
	idx := &debIdx{pkgs: make(map[string]debPkg), prov: make(map[string][]string)}
	newer := "Package: foo\nArchitecture: arm64\nVersion: 2.0-2ubuntu1\nFilename: pool/foo_2.deb\nSHA256: " + strings.Repeat("a", 64) + "\n\n"
	older := "Package: foo\nArchitecture: arm64\nVersion: 2.0-1ubuntu1\nFilename: pool/foo_1.deb\nSHA256: " + strings.Repeat("b", 64) + "\n\n"
	if err := parseIdx(strings.NewReader(newer), idx); err != nil {
		t.Fatal(err)
	}
	if err := parseIdx(strings.NewReader(older), idx); err != nil {
		t.Fatal(err)
	}
	if idx.pkgs["foo"].ver != "2.0-2ubuntu1" {
		t.Fatalf("older suite downgraded package version to %q", idx.pkgs["foo"].ver)
	}
}

func TestLockNoSym(t *testing.T) {
	root := mkTmp(t)
	target := filepath.Join(root, "real.lock")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "sym.lock")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if unlock, err := lockSys(link); err == nil {
		_ = unlock()
		t.Fatal("lockSys followed symlink")
	}
}

func TestDropNetfDup(t *testing.T) {
	tree := &tarTree{
		items: map[string]tarItem{
			"usr/include/linux/netfilter/xt_CONNMARK.h": {kind: tar.TypeReg},
			"usr/include/linux/netfilter/xt_connmark.h": {kind: tar.TypeReg},
			"usr/include/linux/netfilter/xt_Foo.h":      {kind: tar.TypeReg},
			"usr/include/linux/netfilter/xt_FOO.h":      {kind: tar.TypeReg},
		},
	}
	dropNetfDup(tree)
	if _, ok := tree.items["usr/include/linux/netfilter/xt_connmark.h"]; !ok {
		t.Fatal("lowercase netfilter header dropped")
	}
	if _, ok := tree.items["usr/include/linux/netfilter/xt_CONNMARK.h"]; ok {
		t.Fatal("uppercase colliding netfilter header kept")
	}
	kept := 0
	for _, k := range []string{"usr/include/linux/netfilter/xt_FOO.h", "usr/include/linux/netfilter/xt_Foo.h"} {
		if _, ok := tree.items[k]; ok {
			kept++
		}
	}
	if kept != 1 {
		t.Fatalf("uppercase-only collision kept %d entries, want 1", kept)
	}
	if _, ok := tree.items["usr/include/linux/netfilter/xt_FOO.h"]; !ok {
		t.Fatal("deterministic sorted winner xt_FOO.h missing")
	}
}
