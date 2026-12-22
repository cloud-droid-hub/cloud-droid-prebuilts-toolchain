package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

const arMagic = "!<arch>\n"

func debData(src, dest, work string) error {
	list, err := filepath.Glob(filepath.Join(src, "*.deb"))
	if err != nil || len(list) == 0 {
		return fmt.Errorf("no Debian packages found in %s", src)
	}
	sort.Strings(list)
	return debList(list, dest, work)
}

func debList(list []string, dest, work string) (returnErr error) {
	if len(list) == 0 {
		return fmt.Errorf("no Debian packages provided")
	}
	tree, err := newTree(work)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, tree.close()) }()
	for _, name := range list {
		if err := tree.readDeb(name); err != nil {
			return err
		}
	}
	// Ubuntu uses /usr/lib; GNU linker scripts also refer to /lib. Both
	// paths receive separate regular files instead of a merged-/usr link.
	for _, pair := range [][2]string{
		{"lib/aarch64-linux-gnu", "usr/lib/aarch64-linux-gnu"},
		{"lib/ld-linux-aarch64.so.1", "usr/lib/ld-linux-aarch64.so.1"},
	} {
		if _, ok := tree.items[pair[0]]; ok {
			continue
		}
		if _, _, err := tree.resolve(pair[0], make(map[string]bool)); err != nil {
			if _, _, err := tree.resolve(pair[1], make(map[string]bool)); err == nil {
				tree.items[pair[0]] = tarItem{kind: tar.TypeSymlink, link: "/" + pair[1]}
			}
		}
	}
	for _, name := range []string{
		"usr/include/stdio.h",
		"usr/lib/aarch64-linux-gnu/crt1.o",
		"usr/lib/aarch64-linux-gnu/libc.so",
		"usr/lib/aarch64-linux-gnu/pkgconfig/glib-2.0.pc",
	} {
		if _, _, err := tree.resolve(name, make(map[string]bool)); err != nil {
			return fmt.Errorf("target sysroot is incomplete: %w", err)
		}
	}
	if runtime.GOOS == "darwin" {
		dropNetfDup(tree)
	}
	return tree.emit(dest, "")
}

// dropNetfDup removes uppercase Linux netfilter header duplicates that collide
// on case-insensitive macOS APFS (e.g. xt_CONNMARK.h vs xt_connmark.h).
func dropNetfDup(tree *tarTree) {
	seen := make(map[string][]string)
	for name := range tree.items {
		if !strings.HasPrefix(name, "usr/include/linux/netfilter") {
			continue
		}
		low := strings.ToLower(name)
		seen[low] = append(seen[low], name)
	}
	for low, names := range seen {
		if len(names) < 2 {
			continue
		}
		sort.Strings(names)
		keep := names[0]
		for _, name := range names {
			if name == low {
				keep = name
				break
			}
		}
		for _, name := range names {
			if name != keep {
				delete(tree.items, name)
			}
		}
	}
}

type arEntry struct {
	name string
	size int64
	pad  bool
}

func nextAr(r io.Reader) (arEntry, error) {
	var hdr [60]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return arEntry{}, err
	}
	if hdr[58] != '`' || hdr[59] != '\n' {
		return arEntry{}, fmt.Errorf("invalid ar member header")
	}
	rawSize, err := strconv.ParseInt(strings.TrimSpace(string(hdr[48:58])), 10, 64)
	if err != nil || rawSize < 0 {
		return arEntry{}, fmt.Errorf("invalid ar member size: %q", string(hdr[48:58]))
	}
	name := strings.TrimRight(string(hdr[0:16]), " ")
	size := rawSize
	if strings.HasPrefix(name, "#1/") {
		extLen, err := strconv.ParseInt(strings.TrimPrefix(name, "#1/"), 10, 64)
		if err != nil || extLen < 0 || extLen > rawSize {
			return arEntry{}, fmt.Errorf("invalid BSD ar name length: %q", name)
		}
		buf := make([]byte, extLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return arEntry{}, err
		}
		name = strings.TrimRight(string(buf), "\x00")
		size -= extLen
	}
	name = strings.TrimSuffix(name, "/")
	return arEntry{name: name, size: size, pad: rawSize%2 == 1}, nil
}

type zstClose struct {
	*zstd.Decoder
}

func (z zstClose) Close() error {
	z.Decoder.Close()
	return nil
}

func openComp(name string, r io.Reader) (io.ReadCloser, error) {
	switch {
	case strings.HasSuffix(name, ".tar"):
		return io.NopCloser(r), nil
	case strings.HasSuffix(name, ".tar.gz"):
		return gzip.NewReader(r)
	case strings.HasSuffix(name, ".tar.xz"):
		xr, err := xz.NewReader(r)
		if err != nil {
			return nil, err
		}
		return io.NopCloser(xr), nil
	case strings.HasSuffix(name, ".tar.zst"):
		zr, err := zstd.NewReader(r)
		if err != nil {
			return nil, err
		}
		return zstClose{zr}, nil
	default:
		return nil, fmt.Errorf("unsupported Debian member compression: %s", name)
	}
}

func readCtrl(r io.Reader) (map[string]string, error) {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("control file missing from Debian package")
		}
		if err != nil {
			return nil, err
		}
		clean := strings.TrimPrefix(path.Clean(h.Name), "./")
		if clean != "control" {
			continue
		}
		fields := make(map[string]string)
		sc := bufio.NewScanner(tr)
		sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if line == "" || line[0] == ' ' || line[0] == '\t' {
				continue
			}
			key, val, ok := strings.Cut(line, ":")
			if ok {
				fields[strings.TrimSpace(key)] = strings.TrimSpace(val)
			}
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return fields, nil
	}
}

func (tree *tarTree) readDeb(name string) error {
	file, err := openData(name)
	if err != nil {
		return err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return err
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var magic [8]byte
	if _, err := io.ReadFull(file, magic[:]); err != nil || string(magic[:]) != arMagic {
		return fmt.Errorf("invalid Debian archive magic: %s", name)
	}
	var fields map[string]string
	seenData := false
	for {
		ent, err := nextAr(file)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("Debian archive %s: %w", name, err)
		}
		lr := io.LimitReader(file, ent.size)
		switch {
		case strings.HasPrefix(ent.name, "control.tar"):
			rc, err := openComp(ent.name, lr)
			if err != nil {
				return fmt.Errorf("Debian metadata %s: %w", name, err)
			}
			fields, err = readCtrl(rc)
			closeErr := rc.Close()
			if err != nil {
				return fmt.Errorf("Debian metadata %s: %w", name, err)
			}
			if closeErr != nil {
				return fmt.Errorf("Debian metadata %s: %w", name, closeErr)
			}
			arch := fields["Architecture"]
			if arch != "arm64" && arch != "all" {
				return fmt.Errorf("unexpected Debian package architecture: %s (%s)", name, arch)
			}
		case strings.HasPrefix(ent.name, "data.tar"):
			rc, err := openComp(ent.name, lr)
			if err != nil {
				return fmt.Errorf("Debian package %s: %w", name, err)
			}
			err = tree.readTar(rc, debKeep)
			if err == nil {
				_, err = io.Copy(io.Discard, rc)
			}
			closeErr := rc.Close()
			if err != nil {
				return fmt.Errorf("Debian package %s: %w", name, err)
			}
			if closeErr != nil {
				return fmt.Errorf("Debian package %s: %w", name, closeErr)
			}
			seenData = true
		}
		if _, err := io.Copy(io.Discard, lr); err != nil {
			return fmt.Errorf("Debian archive %s: %w", name, err)
		}
		if ent.pad {
			var pad [1]byte
			if _, err := io.ReadFull(file, pad[:]); err != nil && err != io.EOF {
				return fmt.Errorf("Debian archive %s: %w", name, err)
			}
		}
	}
	if fields == nil {
		return fmt.Errorf("Debian metadata missing: %s", name)
	}
	arch := fields["Architecture"]
	if arch != "arm64" && arch != "all" {
		return fmt.Errorf("unexpected Debian package architecture: %s (%s)", name, arch)
	}
	if !seenData {
		return fmt.Errorf("Debian data member missing: %s", name)
	}
	after, err := os.Lstat(name)
	if err != nil || regular(after) != nil || !os.SameFile(before, after) || before.Size() != after.Size() || before.ModTime() != after.ModTime() {
		return fmt.Errorf("Debian package identity changed: %s", name)
	}
	fmt.Printf("package=%s arch=%s version=%s sha256=%x\n", fields["Package"], arch, fields["Version"], hash.Sum(nil))
	return nil
}
