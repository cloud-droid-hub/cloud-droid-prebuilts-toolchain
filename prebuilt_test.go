package version_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func tcCopy(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// tcTree构造只含revision所需入口的项目目录，组件仓默认没有Git元数据。
func tcTree(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	tcCopy(t, "use-prebuilt.sh", filepath.Join(root, "toolchains", "use-prebuilt.sh"))
	tcCopy(t, filepath.Join("..", "build", "git-worktree.sh"),
		filepath.Join(root, "build", "git-worktree.sh"))

	repo := filepath.Join(root, "toolchains")
	bin := filepath.Join(repo, "darwin-arm64", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "cdh-toolchain"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "package version\n\n// Value是三个宿主共用的仓库版本。\nconst Value = \"9.9.9\"\n"
	if err := os.WriteFile(filepath.Join(repo, "version.go"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dest"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root, repo
}

func tcRun(t *testing.T, root, repo string) string {
	t.Helper()
	tool := filepath.Join(root, "toolchains", "use-prebuilt.sh")
	cmd := exec.Command(tcBash(t), tool, "revision",
		"--host", "darwin-arm64",
		"--repo-root", repo,
		"--dest", filepath.Join(root, "dest"))
	out, err := cmd.Output()
	if err != nil {
		note := ""
		if fail, ok := err.(*exec.ExitError); ok {
			note = string(fail.Stderr)
		}
		t.Fatalf("revision失败: %v\n%s", err, note)
	}
	return strings.TrimSpace(string(out))
}

func TestTcRevPlain(t *testing.T) {
	t.Parallel()
	root, repo := tcTree(t)
	if got := tcRun(t, root, repo); got != "nogit-9.9.9" {
		t.Fatalf("纯复制组件仓没有按登记版本标识: %q", got)
	}
}

func TestTcRoot(t *testing.T) {
	root, _ := tcTree(t)
	tool := filepath.Join(root, "toolchains", "use-prebuilt.sh")
	cmd := exec.Command(tcBash(t), tool, "revision", "--host", "darwin-arm64",
		"--dest", filepath.Join(root, "dest"))
	var errs strings.Builder
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != "nogit-9.9.9" {
		t.Fatalf("默认组件根没有采用工具链目录: %v\n%s\n%s", err, out, &errs)
	}
}

func TestTcRevGit(t *testing.T) {
	t.Parallel()
	root, repo := tcTree(t)
	runTcGit(t, repo, "init", "-q", "-b", "main", "--template=")
	runTcGit(t, repo, "config", "user.name", "tc-test")
	runTcGit(t, repo, "config", "user.email", "tc@example.invalid")
	runTcGit(t, repo, "add", "-A")
	runTcGit(t, repo, "commit", "-q", "-m", "prebuilts")
	bare := filepath.Join(t.TempDir(), "origin.git")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	runTcGit(t, bare, "init", "-q", "--bare", "-b", "main", "--template=")
	runTcGit(t, repo, "remote", "add", "origin", bare)
	runTcGit(t, repo, "push", "-q", "-u", "origin", "main")
	got := tcRun(t, root, repo)
	if strings.HasPrefix(got, "nogit-") {
		t.Fatalf("有Git元数据的组件仓退回登记版本: %q", got)
	}
	if len(got) != 40 {
		t.Fatalf("组件仓版本不是提交对象: %q", got)
	}
}

// TestTcRevOuter覆盖打包源码被放进其它仓库的情况：判定不能落到上级仓。
func TestTcRevOuter(t *testing.T) {
	t.Parallel()
	root, repo := tcTree(t)
	runTcGit(t, root, "init", "-q", "-b", "main", "--template=")
	runTcGit(t, root, "config", "user.name", "tc-test")
	runTcGit(t, root, "config", "user.email", "tc@example.invalid")
	runTcGit(t, root, "add", "-A")
	runTcGit(t, root, "commit", "-q", "-m", "outer")
	if got := tcRun(t, root, repo); got != "nogit-9.9.9" {
		t.Fatalf("组件仓版本落到上级仓: %q", got)
	}
}

func tcPinned(t *testing.T) (string, string, string) {
	t.Helper()
	root, repo := tcTree(t)
	for _, dir := range []string{root, repo} {
		runTcGit(t, dir, "init", "-q", "-b", "main", "--template=")
		runTcGit(t, dir, "config", "user.name", "tc-test")
		runTcGit(t, dir, "config", "user.email", "tc@example.invalid")
	}
	runTcGit(t, repo, "add", "-A")
	runTcGit(t, repo, "commit", "-q", "-m", "pinned toolchain")
	cmd := exec.Command("git", "-C", repo, "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	pin := strings.TrimSpace(string(out))
	bare := filepath.Join(t.TempDir(), "origin.git")
	runTcGit(t, root, "init", "-q", "--bare", "-b", "main", "--template=", bare)
	runTcGit(t, repo, "remote", "add", "origin", bare)
	runTcGit(t, repo, "push", "-q", "-u", "origin", "main")
	if err := os.WriteFile(filepath.Join(root, ".gitmodules"), []byte("[submodule \"toolchains\"]\n\tpath = toolchains\n\tbranch = main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTcGit(t, root, "add", "--", ".gitmodules", "build/git-worktree.sh")
	runTcGit(t, root, "update-index", "--add", "--cacheinfo", "160000,"+pin+",toolchains")
	runTcGit(t, root, "commit", "-q", "-m", "register toolchain")
	if err := os.WriteFile(filepath.Join(repo, "later.txt"), []byte("new release\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTcGit(t, repo, "add", "--", "later.txt")
	runTcGit(t, repo, "commit", "-q", "-m", "new release")
	runTcGit(t, repo, "push", "-q", "origin", "main")
	runTcGit(t, repo, "switch", "--detach", "-q", pin)
	return root, repo, pin
}

func TestTcPinned(t *testing.T) {
	root, repo, pin := tcPinned(t)
	for range 2 {
		if got := tcRun(t, root, repo); got != pin {
			t.Fatalf("登记组件版本=%q want=%q", got, pin)
		}
		cmd := exec.Command("git", "-C", repo, "symbolic-ref", "--quiet", "HEAD")
		if err := cmd.Run(); err == nil {
			t.Fatal("登记detached组件被切换分支")
		}
	}
}

func TestTcUnpinned(t *testing.T) {
	root, repo, _ := tcPinned(t)
	runTcGit(t, root, "update-index", "--cacheinfo", "160000,"+tcRev(t, repo, "origin/main")+",toolchains")
	runTcGit(t, root, "commit", "-q", "-m", "register newer toolchain")
	tool := filepath.Join(root, "toolchains", "use-prebuilt.sh")
	cmd := exec.Command(tcBash(t), tool, "revision", "--host", "darwin-arm64", "--dest", filepath.Join(root, "dest"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("未登记detached组件通过检查: %s", out)
	}
}

func TestTcNewerRev(t *testing.T) {
	root, repo, _ := tcPinned(t)
	newer := tcRev(t, repo, "origin/main")
	runTcGit(t, repo, "switch", "--detach", "-q", newer)
	tool := filepath.Join(root, "toolchains", "use-prebuilt.sh")
	cmd := exec.Command(tcBash(t), tool, "revision", "--host", "darwin-arm64", "--dest", filepath.Join(root, "dest"))
	out, err := cmd.Output()
	var fail *exec.ExitError
	if !errors.As(err, &fail) || fail.ExitCode() != 2 || len(out) != 0 ||
		!strings.Contains(string(fail.Stderr), "与主仓登记引用不符") {
		t.Fatalf("未拒绝未登记的分离检出: err=%v, stdout=%q", err, out)
	}
	if got := tcRev(t, repo, "HEAD"); got != newer {
		t.Fatalf("拒绝后工具链提交=%q，预期=%q", got, newer)
	}
	err = exec.Command("git", "-C", repo, "symbolic-ref", "--quiet", "HEAD").Run()
	if !errors.As(err, &fail) || fail.ExitCode() != 1 {
		t.Fatalf("拒绝后未保留分离检出: %v", err)
	}
}

func tcRev(t *testing.T, repo, ref string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "rev-parse", ref).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func tcBash(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "toolchains", "bash.sh")
}

func runTcGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
