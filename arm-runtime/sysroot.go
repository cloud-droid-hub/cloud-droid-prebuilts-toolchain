package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ulikunitz/xz"
	"golang.org/x/sys/unix"
)

const (
	sysSchema  = "cdh.arm64-sysroot.v1"
	defSuite   = "resolute"
	defMirror  = "https://ports.ubuntu.com/ubuntu-ports"
	dlWorkers  = 6
	httpMaxTry = 3
)

type sysOpt struct {
	dest   string
	mirror string
	cache  string
	suite  string
	force  bool
	client *http.Client
}

type debPkg struct {
	name    string
	arch    string
	ver     string
	file    string
	sha256  string
	size    int64
	deps    []string
	preDeps []string
	prov    []string
}

type debIdx struct {
	pkgs map[string]debPkg
	prov map[string][]string
}

var baseSeeds = []string{
	"base-files",
	"libc6-dev",
	"libgcc-GCC-dev",
	"libstdc++-GCC-dev",
	"libglib2.0-dev",
	"zlib1g-dev",
	"libfdt-dev",
	"liblzma-dev",
	"libdrm-dev",
	"libdrm-intel1",
	"libegl-dev",
	"libepoxy-dev",
	"libgbm-dev",
	"libva-dev",
	"libvulkan-dev",
}

func sysRecipe(suite string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|suite=%s|seeds=%s\n", sysSchema, suite, strings.Join(baseSeeds, ","))
	return hex.EncodeToString(h.Sum(nil))
}

func sysProbes() []string {
	return []string{
		"usr/include/stdio.h",
		"usr/lib/aarch64-linux-gnu/crt1.o",
		"usr/lib/aarch64-linux-gnu/libc.so",
		"usr/lib/aarch64-linux-gnu/pkgconfig/glib-2.0.pc",
	}
}

func sysCached(dest, recipe string) bool {
	raw, err := os.ReadFile(dest + ".digest")
	if err != nil {
		return false
	}
	want := "recipe=" + recipe
	matched := false
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == want {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	for _, rel := range sysProbes() {
		info, err := os.Lstat(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil || regular(info) != nil {
			return false
		}
	}
	return true
}

func sysrootRun(opt sysOpt) error {
	dest, err := filepath.Abs(opt.dest)
	if err != nil {
		return err
	}
	suite := strings.TrimSpace(opt.suite)
	if suite == "" {
		suite = defSuite
	}
	mirror := strings.TrimRight(strings.TrimSpace(opt.mirror), "/")
	if mirror == "" {
		if env := strings.TrimSpace(os.Getenv("CDH_ARM_MIRROR")); env != "" {
			mirror = strings.TrimRight(env, "/")
		} else {
			mirror = defMirror
		}
	}
	cache := strings.TrimSpace(opt.cache)
	if cache == "" {
		cache = dest + "-cache"
	} else if cache, err = filepath.Abs(cache); err != nil {
		return err
	}
	recipe := sysRecipe(suite)
	if err := safeDir(filepath.Dir(dest)); err != nil {
		return err
	}
	unlock, err := lockSys(dest + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	if !opt.force && sysCached(dest, recipe) {
		fmt.Printf("sysroot=%s cached=1 recipe=%s\n", dest, recipe)
		return nil
	}
	client := opt.client
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	idxDir := filepath.Join(cache, "index")
	debDir := filepath.Join(cache, "debs")
	if err := safeDir(idxDir); err != nil {
		return err
	}
	if err := safeDir(debDir); err != nil {
		return err
	}
	idx, err := loadIdx(client, mirror, suite, idxDir)
	if err != nil {
		return err
	}
	gccMaj, err := findGccMaj(idx)
	if err != nil {
		return err
	}
	seeds := make([]string, 0, len(baseSeeds))
	for _, s := range baseSeeds {
		name := strings.ReplaceAll(s, "GCC", gccMaj)
		if _, ok := idx.pkgs[name]; !ok {
			if name == "libdrm-intel1" {
				// Some arm64 suites omit Intel-only libdrm-intel1; libdrm-dev covers arm64 DRM.
				continue
			}
			return fmt.Errorf("missing Ubuntu %s arm64 seed package: %s", suite, name)
		}
		seeds = append(seeds, name)
	}
	pkgs, err := resolveDeps(idx, seeds)
	if err != nil {
		return err
	}
	debPaths, pkgHash, err := fetchDebs(client, mirror, debDir, pkgs)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), "arm-sysroot-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	outDir := filepath.Join(stage, "root")
	if err := debList(debPaths, outDir, ""); err != nil {
		return err
	}
	if err := replaceDir(outDir, dest); err != nil {
		return err
	}
	marker := fmt.Sprintf("schema=%s\nsuite=%s\ngcc=%s\nrecipe=%s\npackages=%s\ncount=%d\n",
		sysSchema, suite, gccMaj, recipe, pkgHash, len(pkgs))
	if err := writeAtom(dest+".digest", []byte(marker), 0o644); err != nil {
		return err
	}
	fmt.Printf("sysroot=%s cached=0 suite=%s gcc=%s packages=%d recipe=%s\n",
		dest, suite, gccMaj, len(pkgs), recipe)
	return nil
}

func lockSys(lockPath string) (func() error, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open sysroot lock %s: %w", lockPath, err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock sysroot %s: %w", lockPath, err)
	}
	return func() error {
		return errors.Join(unix.Flock(int(f.Fd()), unix.LOCK_UN), f.Close())
	}, nil
}

func replaceDir(src, dest string) error {
	info, err := os.Lstat(dest)
	if os.IsNotExist(err) {
		return publish(src, dest)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("sysroot destination is not a directory: %s", dest)
	}
	if err := swapCopy(unix.AT_FDCWD, src, dest); err != nil {
		return err
	}
	return os.RemoveAll(src)
}

func writeAtom(dest string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dest)
	if err := safeDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "cdh-digest-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	ok = true
	return nil
}

func loadIdx(client *http.Client, mirror, suite, idxDir string) (*debIdx, error) {
	idx := &debIdx{
		pkgs: make(map[string]debPkg),
		prov: make(map[string][]string),
	}
	suites := []struct {
		name string
		req  bool
	}{
		{suite, true},
		{suite + "-updates", false},
		{suite + "-security", false},
	}
	comps := []string{"main", "universe"}
	for _, su := range suites {
		relURL := fmt.Sprintf("%s/dists/%s/Release", mirror, su.name)
		relSums, err := fetchRel(client, relURL)
		if err != nil {
			if !su.req {
				continue
			}
			return nil, fmt.Errorf("fetch %s Release: %w", su.name, err)
		}
		for _, comp := range comps {
			relPath := comp + "/binary-arm64/Packages.xz"
			wantSHA, ok := relSums[relPath]
			if !ok {
				if su.req {
					return nil, fmt.Errorf("missing %s in %s Release", relPath, su.name)
				}
				continue
			}
			cacheFile := filepath.Join(idxDir, su.name+"-"+comp+"-arm64.xz")
			pkgURL := fmt.Sprintf("%s/dists/%s/%s", mirror, su.name, relPath)
			if err := fetchFile(client, pkgURL, cacheFile, wantSHA, -1); err != nil {
				return nil, fmt.Errorf("fetch %s: %w", pkgURL, err)
			}
			if err := parseIdxFile(cacheFile, idx); err != nil {
				return nil, fmt.Errorf("parse %s: %w", cacheFile, err)
			}
		}
	}
	return idx, nil
}

func fetchRel(client *http.Client, url string) (map[string]string, error) {
	body, err := httpBytes(client, url)
	if err != nil {
		return nil, err
	}
	sums := make(map[string]string)
	inSHA := false
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inSHA = strings.HasPrefix(line, "SHA256:")
			continue
		}
		if !inSHA {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) >= 3 && len(parts[0]) == 64 {
			sums[parts[2]] = strings.ToLower(parts[0])
		}
	}
	return sums, sc.Err()
}

func parseIdxFile(path string, idx *debIdx) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	xr, err := xz.NewReader(f)
	if err != nil {
		return err
	}
	return parseIdx(xr, idx)
}

func parseIdx(r io.Reader, idx *debIdx) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 128<<10), 4<<20)
	var cur debPkg
	flush := func() {
		if cur.name == "" || cur.file == "" || cur.sha256 == "" {
			cur = debPkg{}
			return
		}
		if cur.arch != "arm64" && cur.arch != "all" {
			cur = debPkg{}
			return
		}
		if old, exists := idx.pkgs[cur.name]; exists && verCmp(cur.ver, old.ver) <= 0 {
			cur = debPkg{}
			return
		}
		idx.pkgs[cur.name] = cur
		for _, p := range cur.prov {
			idx.prov[p] = append(idx.prov[p], cur.name)
		}
		cur = debPkg{}
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			flush()
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			continue
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch key {
		case "Package":
			cur.name = val
		case "Architecture":
			cur.arch = val
		case "Version":
			cur.ver = val
		case "Filename":
			cur.file = val
		case "SHA256":
			cur.sha256 = strings.ToLower(val)
		case "Size":
			cur.size, _ = strconv.ParseInt(val, 10, 64)
		case "Depends":
			cur.deps = splitDeps(val)
		case "Pre-Depends":
			cur.preDeps = splitDeps(val)
		case "Provides":
			for _, item := range strings.Split(val, ",") {
				if name := stripDep(item); name != "" {
					cur.prov = append(cur.prov, name)
				}
			}
		}
	}
	flush()
	return sc.Err()
}

func splitDeps(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func stripDep(raw string) string {
	s := strings.TrimSpace(raw)
	if idx := strings.IndexByte(s, '('); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func findGccMaj(idx *debIdx) (string, error) {
	for _, meta := range []string{"g++", "gcc"} {
		pkg, ok := idx.pkgs[meta]
		if !ok {
			continue
		}
		for _, clause := range pkg.deps {
			for _, alt := range strings.Split(clause, "|") {
				name := stripDep(alt)
				for _, pfx := range []string{"g++-", "gcc-"} {
					if tail, ok := strings.CutPrefix(name, pfx); ok {
						if tail != "" && allDigits(tail) {
							return tail, nil
						}
					}
				}
			}
		}
	}
	// Fallback: highest libstdc++-<N>-dev present in index.
	best := 0
	for name := range idx.pkgs {
		if tail, ok := strings.CutPrefix(name, "libstdc++-"); ok {
			if maj, ok := strings.CutSuffix(tail, "-dev"); ok && allDigits(maj) {
				if n, err := strconv.Atoi(maj); err == nil && n > best {
					best = n
				}
			}
		}
	}
	if best > 0 {
		return strconv.Itoa(best), nil
	}
	return "", fmt.Errorf("cannot determine GCC major version from index")
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func verCmp(a, b string) int {
	if a == b {
		return 0
	}
	ea, ua, ra := splitVer(a)
	eb, ub, rb := splitVer(b)
	if ea != eb {
		if ea < eb {
			return -1
		}
		return 1
	}
	if c := verPart(ua, ub); c != 0 {
		return c
	}
	return verPart(ra, rb)
}

func splitVer(v string) (int, string, string) {
	epoch := 0
	if e, rest, ok := strings.Cut(v, ":"); ok {
		if n, err := strconv.Atoi(e); err == nil {
			epoch = n
			v = rest
		}
	}
	up, rev := v, ""
	if idx := strings.LastIndexByte(v, '-'); idx >= 0 {
		up = v[:idx]
		rev = v[idx+1:]
	}
	return epoch, up, rev
}

func isDig(c byte) bool {
	return c >= '0' && c <= '9'
}

func debOrd(c byte) int {
	switch {
	case c == '~':
		return -1
	case c == 0:
		return 0
	case (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z'):
		return int(c)
	default:
		return int(c) + 256
	}
}

func verPart(a, b string) int {
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		for (i < len(a) && !isDig(a[i])) || (j < len(b) && !isDig(b[j])) {
			var ca, cb byte
			if i < len(a) && !isDig(a[i]) {
				ca = a[i]
				i++
			}
			if j < len(b) && !isDig(b[j]) {
				cb = b[j]
				j++
			}
			if ca != cb {
				if debOrd(ca) < debOrd(cb) {
					return -1
				}
				return 1
			}
		}
		for i < len(a) && a[i] == '0' {
			i++
		}
		for j < len(b) && b[j] == '0' {
			j++
		}
		sa, sb := i, j
		for i < len(a) && isDig(a[i]) {
			i++
		}
		for j < len(b) && isDig(b[j]) {
			j++
		}
		da, db := a[sa:i], b[sb:j]
		if len(da) != len(db) {
			if len(da) < len(db) {
				return -1
			}
			return 1
		}
		if da != db {
			if da < db {
				return -1
			}
			return 1
		}
	}
	return 0
}

func resolveDeps(idx *debIdx, seeds []string) ([]debPkg, error) {
	chosen := make(map[string]bool, len(seeds)*4)
	queue := make([]string, 0, len(seeds)*4)
	add := func(name string) {
		if !chosen[name] {
			chosen[name] = true
			queue = append(queue, name)
		}
	}
	for _, s := range seeds {
		if _, ok := idx.pkgs[s]; !ok {
			return nil, fmt.Errorf("seed package not found: %s", s)
		}
		add(s)
	}
	for i := 0; i < len(queue); i++ {
		pkg := idx.pkgs[queue[i]]
		allClauses := make([]string, 0, len(pkg.preDeps)+len(pkg.deps))
		allClauses = append(allClauses, pkg.preDeps...)
		allClauses = append(allClauses, pkg.deps...)
		for _, clause := range allClauses {
			if pick, ok := pickDep(idx, chosen, clause); ok {
				add(pick)
			}
		}
	}
	names := make([]string, 0, len(chosen))
	for name := range chosen {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]debPkg, 0, len(names))
	for _, name := range names {
		out = append(out, idx.pkgs[name])
	}
	return out, nil
}

func pickDep(idx *debIdx, chosen map[string]bool, clause string) (string, bool) {
	alts := strings.Split(clause, "|")
	for _, alt := range alts {
		name := stripDep(alt)
		if name == "" {
			continue
		}
		if chosen[name] {
			return name, false
		}
		for _, p := range idx.prov[name] {
			if chosen[p] {
				return p, false
			}
		}
	}
	for _, alt := range alts {
		name := stripDep(alt)
		if name == "" {
			continue
		}
		if _, ok := idx.pkgs[name]; ok {
			return name, true
		}
	}
	for _, alt := range alts {
		name := stripDep(alt)
		if name == "" {
			continue
		}
		provs := append([]string(nil), idx.prov[name]...)
		sort.Strings(provs)
		for _, p := range provs {
			if _, ok := idx.pkgs[p]; ok {
				return p, true
			}
		}
	}
	return "", false
}

func fetchDebs(client *http.Client, mirror, debDir string, pkgs []debPkg) ([]string, string, error) {
	paths := make([]string, len(pkgs))
	h := sha256.New()
	for i, pkg := range pkgs {
		base := filepath.Base(pkg.file)
		paths[i] = filepath.Join(debDir, base)
		fmt.Fprintf(h, "%s=%s@%s\n", pkg.name, pkg.ver, pkg.sha256)
	}
	pkgHash := hex.EncodeToString(h.Sum(nil))
	jobs := make(chan int, len(pkgs))
	for i := range pkgs {
		jobs <- i
	}
	close(jobs)
	var mu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	workers := dlWorkers
	if len(pkgs) < workers {
		workers = len(pkgs)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				mu.Lock()
				failed := firstErr != nil
				mu.Unlock()
				if failed {
					return
				}
				pkg := pkgs[i]
				url := mirror + "/" + strings.TrimLeft(pkg.file, "/")
				if err := fetchFile(client, url, paths[i], pkg.sha256, pkg.size); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("download %s (%s): %w", pkg.name, url, err)
					}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, "", firstErr
	}
	return paths, pkgHash, nil
}

func checkSHA(path, want string, wantSize int64) bool {
	info, err := os.Lstat(path)
	if err != nil || regular(info) != nil {
		return false
	}
	if wantSize >= 0 && info.Size() != wantSize {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return hex.EncodeToString(h.Sum(nil)) == want
}

func fetchFile(client *http.Client, url, dest, wantSHA string, wantSize int64) error {
	if wantSHA != "" && checkSHA(dest, wantSHA, wantSize) {
		return nil
	}
	var lastErr error
	for try := 0; try < httpMaxTry; try++ {
		lastErr = dlOnce(client, url, dest, wantSHA, wantSize)
		if lastErr == nil {
			return nil
		}
		time.Sleep(time.Duration(try+1) * time.Second)
	}
	return lastErr
}

func dlOnce(client *http.Client, url, dest, wantSHA string, wantSize int64) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
	}
	dir := filepath.Dir(dest)
	f, err := os.CreateTemp(dir, "cdh-dl-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), resp.Body)
	if err != nil {
		_ = f.Close()
		return err
	}
	if wantSize >= 0 && n != wantSize {
		_ = f.Close()
		return fmt.Errorf("size mismatch for %s: got=%d want=%d", url, n, wantSize)
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if wantSHA != "" && gotSHA != wantSHA {
		_ = f.Close()
		return fmt.Errorf("SHA-256 mismatch for %s: got=%s want=%s", url, gotSHA, wantSHA)
	}
	if err := f.Chmod(0o644); err != nil {
		_ = f.Close()
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	ok = true
	return nil
}

func httpBytes(client *http.Client, url string) ([]byte, error) {
	var lastErr error
	for try := 0; try < httpMaxTry; try++ {
		resp, err := client.Get(url)
		if err != nil {
			lastErr = err
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		data, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			lastErr = fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
			if resp.StatusCode == http.StatusNotFound {
				return nil, lastErr
			}
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		if readErr != nil {
			lastErr = readErr
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		return data, nil
	}
	return nil, lastErr
}
