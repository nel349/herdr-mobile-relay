package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runTestGit(t *testing.T, root string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = root
	command.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

func TestWorkspaceFileReadsStayInsideRoot(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeTestFile(t, filepath.Join(root, "src", "main.go"), "package main\n")
	writeTestFile(t, outside, "secret\n")
	if err := os.Symlink(outside, filepath.Join(root, "linked.txt")); err != nil {
		t.Fatal(err)
	}

	preview, err := ReadFile(root, "src/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if preview.Kind != "text" || preview.Text != "package main\n" {
		t.Fatalf("preview = %#v", preview)
	}
	for _, path := range []string{"../outside.txt", "/etc/passwd", "linked.txt"} {
		if _, err := ReadFile(root, path); err == nil {
			t.Fatalf("ReadFile(%q) escaped or followed a symlink", path)
		}
	}

	tree, err := TreeFor(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range tree.Entries {
		if entry.Path == "linked.txt" {
			t.Fatal("workspace tree exposed a symlink")
		}
	}
}

func TestWorkspaceTreeSkipsGeneratedDirectories(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "src", "app.ts"), "export {};\n")
	writeTestFile(t, filepath.Join(root, "node_modules", "package", "index.js"), "ignored\n")
	writeTestFile(t, filepath.Join(root, ".git", "config"), "ignored\n")

	tree, err := TreeFor(root)
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(tree.Entries))
	for _, entry := range tree.Entries {
		paths = append(paths, entry.Path)
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "src/app.ts") || strings.Contains(joined, "node_modules") || strings.Contains(joined, ".git") {
		t.Fatalf("tree paths = %q", joined)
	}
}

func TestGitInspectionHandlesUntrackedAndDeletedFiles(t *testing.T) {
	root := t.TempDir()
	runTestGit(t, root, "init", "--quiet")
	writeTestFile(t, filepath.Join(root, "tracked.txt"), "tracked line\n")
	runTestGit(t, root, "add", "tracked.txt")
	runTestGit(t, root,
		"-c", "user.name=Test",
		"-c", "user.email=test@example.invalid",
		"commit", "--quiet", "-m", "initial",
	)
	if err := os.Remove(filepath.Join(root, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "new.txt"), "new line\n")

	status, err := GitStatusFor(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Available {
		t.Fatal("initialized repository reported unavailable")
	}
	statuses := make(map[string]string)
	for _, file := range status.Files {
		statuses[file.Path] = file.Status
	}
	if !strings.Contains(statuses["tracked.txt"], "D") || statuses["new.txt"] != "??" {
		t.Fatalf("statuses = %#v", statuses)
	}

	deleted, err := GitDiffFor(context.Background(), root, "tracked.txt")
	if err != nil {
		t.Fatalf("deleted diff: %v", err)
	}
	if !strings.Contains(deleted.Diff, "-tracked line") {
		t.Fatalf("deleted diff = %q", deleted.Diff)
	}
	untracked, err := GitDiffFor(context.Background(), root, "new.txt")
	if err != nil {
		t.Fatalf("untracked diff: %v", err)
	}
	if !strings.Contains(untracked.Diff, "+new line") {
		t.Fatalf("untracked diff = %q", untracked.Diff)
	}
	if _, err := GitDiffFor(context.Background(), root, "unchanged.txt"); err == nil {
		t.Fatal("diff for a path outside Git status unexpectedly succeeded")
	}
}

func TestGitStatusReportsConfiguredUpstreamDistance(t *testing.T) {
	remote := t.TempDir()
	runTestGit(t, remote, "init", "--quiet", "--bare")
	root := t.TempDir()
	runTestGit(t, root, "init", "--quiet")
	writeTestFile(t, filepath.Join(root, "tracked.txt"), "first\n")
	runTestGit(t, root, "add", "tracked.txt")
	runTestGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", "initial")
	runTestGit(t, root, "remote", "add", "origin", remote)
	runTestGit(t, root, "push", "--quiet", "--set-upstream", "origin", "HEAD")

	status, err := GitStatusFor(context.Background(), root)
	if err != nil || status.Ahead == nil || status.Behind == nil || *status.Ahead != 0 || *status.Behind != 0 {
		t.Fatalf("initial upstream status = %#v, %v", status, err)
	}

	writeTestFile(t, filepath.Join(root, "tracked.txt"), "second\n")
	runTestGit(t, root, "add", "tracked.txt")
	runTestGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "-m", "ahead")
	status, err = GitStatusFor(context.Background(), root)
	if err != nil || status.Ahead == nil || status.Behind == nil || *status.Ahead != 1 || *status.Behind != 0 {
		t.Fatalf("ahead upstream status = %#v, %v", status, err)
	}
}

// 18 Nov 2026: tech-moderator's tree stopped at its 4000 entries inside the first big folders, and
// seven of its twenty-seven top-level entries never reached the phone.
func TestWorkspaceTreeListsEveryLevelBeforeGoingDeeper(t *testing.T) {
	root := t.TempDir()
	for index := range maxTreeEntries {
		writeTestFile(t, filepath.Join(root, "a-big", "deep", fmt.Sprintf("f%05d.txt", index)), "x")
	}
	writeTestFile(t, filepath.Join(root, "z-last.txt"), "x")
	writeTestFile(t, filepath.Join(root, "m-folder", "inside.txt"), "x")

	tree, err := TreeFor(root)
	if err != nil {
		t.Fatal(err)
	}
	if !tree.Truncated || len(tree.Entries) != maxTreeEntries {
		t.Fatalf("truncated = %v, entries = %d; want the limit reached", tree.Truncated, len(tree.Entries))
	}
	paths := map[string]bool{}
	for _, entry := range tree.Entries {
		paths[entry.Path] = true
	}
	for _, want := range []string{"a-big", "m-folder", "z-last.txt", "a-big/deep", "m-folder/inside.txt"} {
		if !paths[want] {
			t.Errorf("tree is missing %q, which sits above the folder that ran past the limit", want)
		}
	}
}

func TestWorkspaceFolderListsOneFolderWhole(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "src", "b.ts"), "x")
	writeTestFile(t, filepath.Join(root, "src", "A.ts"), "x")
	writeTestFile(t, filepath.Join(root, "src", "lib", "deep.ts"), "x")
	writeTestFile(t, filepath.Join(root, "src", "node_modules", "pkg", "index.js"), "x")
	writeTestFile(t, filepath.Join(root, "top.md"), "x")
	if err := os.Symlink(filepath.Join(root, "src"), filepath.Join(root, "src", "loop")); err != nil {
		t.Fatal(err)
	}

	folder, err := FolderFor(root, "src")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, entry := range folder.Entries {
		got = append(got, entry.Path+":"+entry.Kind)
	}
	want := "src/lib:directory src/A.ts:file src/b.ts:file"
	if strings.Join(got, " ") != want || folder.Truncated {
		t.Fatalf("folder src = %q (truncated %v), want %q", strings.Join(got, " "), folder.Truncated, want)
	}

	top, err := FolderFor(root, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(top.Entries) != 2 || top.Entries[0].Path != "src" || top.Entries[1].Path != "top.md" {
		t.Fatalf("top folder = %+v", top.Entries)
	}

	for _, refused := range []string{"../", "..", "/etc", "src/../..", "top.md", "src/loop", "src/node_modules", "missing"} {
		if _, err := FolderFor(root, refused); err == nil {
			t.Errorf("FolderFor(%q) listed something outside what the tree shows", refused)
		}
	}
}

func TestWorkspaceFolderStopsAtTheLimit(t *testing.T) {
	root := t.TempDir()
	for index := range maxTreeEntries + 1 {
		writeTestFile(t, filepath.Join(root, "many", fmt.Sprintf("f%05d.txt", index)), "x")
	}
	folder, err := FolderFor(root, "many")
	if err != nil {
		t.Fatal(err)
	}
	if !folder.Truncated || len(folder.Entries) != maxTreeEntries {
		t.Fatalf("truncated = %v, entries = %d", folder.Truncated, len(folder.Entries))
	}
}
