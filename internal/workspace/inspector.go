package workspace

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/0cv/herdr-mobile-relay/internal/childenv"
)

const (
	maxTreeEntries = 4000
	maxTextBytes   = 1024 * 1024
	maxImageBytes  = 5 * 1024 * 1024
	maxDiffBytes   = 1024 * 1024
	maxGitBytes    = 8 * 1024 * 1024
	gitTimeout     = 8 * time.Second
)

var ignoredDirectories = map[string]bool{
	".git": true, ".expo": true, ".next": true, ".turbo": true, ".vite": true,
	"Pods": true, "build": true, "coverage": true, "dist": true, "node_modules": true,
}

var gitSlots = make(chan struct{}, 4)

type Error struct {
	Message string
}

func (e *Error) Error() string { return e.Message }

func publicError(message string) error { return &Error{Message: message} }

type TreeEntry struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	Size int64  `json:"size,omitempty"`
}

type Tree struct {
	Root      string      `json:"root"`
	Entries   []TreeEntry `json:"entries"`
	Truncated bool        `json:"truncated,omitempty"`
}

type File struct {
	Path      string `json:"path"`
	MediaType string `json:"media_type"`
	Kind      string `json:"kind"`
	Text      string `json:"text,omitempty"`
	DataURL   string `json:"data_url,omitempty"`
	Size      int64  `json:"size"`
	// Modified is when the file last changed, in nanoseconds since 1970: a video read in parts
	// is one file only while every part carries the same time and size.
	Modified int64 `json:"modified,omitempty"`
}

// FilePart is one stretch of a video's bytes, base64 in Data.
type FilePart struct {
	Path      string `json:"path"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Modified  int64  `json:"modified"`
	Offset    int64  `json:"offset"`
	Data      string `json:"data"`
}

// MaxPartBytes is the most a part holds: base64 makes it a third bigger, and one message to the
// phone stays well under the 4 MB a client's queue takes.
const MaxPartBytes = 2 * 1024 * 1024

// videoTypes are the videos the iPhone plays, by extension; the system's own table may lack them.
var videoTypes = map[string]string{".mp4": "video/mp4", ".m4v": "video/x-m4v", ".mov": "video/quicktime"}

type GitFile struct {
	Path         string `json:"path"`
	OriginalPath string `json:"original_path,omitempty"`
	Status       string `json:"status"`
}

type GitStatus struct {
	Available bool      `json:"available"`
	Branch    string    `json:"branch,omitempty"`
	Ahead     *int      `json:"ahead,omitempty"`
	Behind    *int      `json:"behind,omitempty"`
	Files     []GitFile `json:"files"`
	Truncated bool      `json:"truncated,omitempty"`
}

type GitDiff struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

type rootContext struct {
	path string
	root *os.Root
}

func openWorkspace(path string) (*rootContext, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, publicError("Workspace path is unavailable")
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, publicError("Workspace is unavailable")
	}
	info, err := os.Stat(canonical)
	if err != nil || !info.IsDir() {
		return nil, publicError("Workspace is unavailable")
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, publicError("Workspace could not be opened")
	}
	return &rootContext{path: canonical, root: root}, nil
}

func (r *rootContext) Close() { _ = r.root.Close() }

func safePath(path string) (string, error) {
	path = filepath.ToSlash(strings.TrimSpace(path))
	if path == "" || path == "." || !fs.ValidPath(path) {
		return "", publicError("Invalid workspace-relative path")
	}
	return path, nil
}

func (r *rootContext) regularFile(path string) (*os.File, fs.FileInfo, error) {
	path, err := safePath(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := r.root.Lstat(path)
	if err != nil {
		return nil, nil, publicError("Workspace file was not found")
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, nil, publicError("Workspace preview only supports regular files")
	}
	file, err := r.root.Open(path)
	if err != nil {
		return nil, nil, publicError("Workspace file could not be opened")
	}
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		_ = file.Close()
		return nil, nil, publicError("Workspace file changed while it was opening")
	}
	return file, opened, nil
}

// TreeFor lists the workspace level by level, up to maxTreeEntries: every entry at the top, then
// every entry one folder down, and so on, so a large folder runs out the limit only below the levels
// already listed (18 Nov 2026: a depth-first walk spent it in the first folders, and seven of
// tech-moderator's twenty-seven top-level entries were never listed).
func TreeFor(workspace string) (Tree, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return Tree{}, err
	}
	defer root.Close()

	fsys := root.root.FS()
	entries, truncated, err := listFolder(fsys, ".", make([]TreeEntry, 0, 256), maxTreeEntries)
	if err != nil {
		return Tree{}, publicError("Workspace tree could not be read")
	}
	// Each folder listed is read in turn after the level it sits on; one that cannot be read is
	// left empty rather than failing the tree.
	for next := 0; next < len(entries) && !truncated; next++ {
		if entries[next].Kind != "directory" {
			continue
		}
		entries, truncated, _ = listFolder(fsys, entries[next].Path, entries, maxTreeEntries)
	}
	sortTree(entries)
	return Tree{Root: root.path, Entries: entries, Truncated: truncated}, nil
}

// FolderFor lists what sits directly in one folder of the workspace ("" for the top), whole up to
// maxTreeEntries, so a folder opened on the phone is never missing what a cut tree left out. It
// opens only what the tree shows: no symlinked folder and no generated one such as node_modules.
func FolderFor(workspace, folder string) (Tree, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return Tree{}, err
	}
	defer root.Close()
	dir := "."
	if folder = filepath.ToSlash(strings.TrimSpace(folder)); folder != "" && folder != "." {
		if dir, err = safePath(folder); err != nil {
			return Tree{}, err
		}
		for _, part := range strings.Split(dir, "/") {
			if ignoredDirectories[part] {
				return Tree{}, publicError("Workspace folder is not shown")
			}
		}
		info, statErr := root.root.Lstat(dir)
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return Tree{}, publicError("Workspace folder was not found")
		}
	}
	entries, truncated, err := listFolder(root.root.FS(), dir, make([]TreeEntry, 0, 64), maxTreeEntries)
	if err != nil {
		return Tree{}, publicError("Workspace folder could not be read")
	}
	sortTree(entries)
	return Tree{Root: root.path, Entries: entries, Truncated: truncated}, nil
}

// listFolder appends what sits directly in dir to entries, as the tree shows it, until entries
// holds limit; it says whether it stopped there with more left.
func listFolder(fsys fs.FS, dir string, entries []TreeEntry, limit int) ([]TreeEntry, bool, error) {
	found, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return entries, false, err
	}
	for _, entry := range found {
		name := entry.Name()
		if entry.Type()&os.ModeSymlink != 0 || (entry.IsDir() && ignoredDirectories[name]) {
			continue
		}
		if len(entries) >= limit {
			return entries, true, nil
		}
		kind := "directory"
		var size int64
		if !entry.IsDir() {
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() {
				continue
			}
			kind, size = "file", info.Size()
		}
		path := name
		if dir != "." {
			path = dir + "/" + name
		}
		entries = append(entries, TreeEntry{Path: path, Name: name, Kind: kind, Size: size})
	}
	return entries, false, nil
}

// sortTree puts each folder's entries together, folders first, then by name.
func sortTree(entries []TreeEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		leftParent, rightParent := filepath.Dir(entries[i].Path), filepath.Dir(entries[j].Path)
		if leftParent != rightParent {
			return entries[i].Path < entries[j].Path
		}
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind == "directory"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
}

func ReadFile(workspace, path string) (File, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return File{}, err
	}
	defer root.Close()
	path, err = safePath(path)
	if err != nil {
		return File{}, err
	}
	file, info, err := root.regularFile(path)
	if err != nil {
		return File{}, err
	}
	defer file.Close()
	return preview(file, info, path)
}

// ReadFilePart reads one part of a video in the workspace, from offset, at most length bytes.
func ReadFilePart(workspace, path string, offset int64, length int) (FilePart, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return FilePart{}, err
	}
	defer root.Close()
	path, err = safePath(path)
	if err != nil {
		return FilePart{}, err
	}
	file, info, err := root.regularFile(path)
	if err != nil {
		return FilePart{}, err
	}
	defer file.Close()
	return part(file, info, path, offset, length)
}

// part reads a stretch of an opened video; any other file is refused, so the preview limits hold.
func part(file *os.File, info fs.FileInfo, path string, offset int64, length int) (FilePart, error) {
	video, ok := videoTypes[strings.ToLower(filepath.Ext(path))]
	if !ok {
		return FilePart{}, publicError("Only videos are read in parts")
	}
	if offset < 0 || offset >= info.Size() {
		return FilePart{}, publicError("That part is outside the file")
	}
	if length <= 0 || length > MaxPartBytes {
		length = MaxPartBytes
	}
	if left := info.Size() - offset; int64(length) > left {
		length = int(left)
	}
	data := make([]byte, length)
	read, err := file.ReadAt(data, offset)
	if (err != nil && !errors.Is(err, io.EOF)) || read == 0 {
		return FilePart{}, publicError("Workspace file could not be read")
	}
	return FilePart{
		Path: path, MediaType: video, Size: info.Size(), Modified: info.ModTime().UnixNano(),
		Offset: offset, Data: base64.StdEncoding.EncodeToString(data[:read]),
	}, nil
}

// preview reads an opened file for the phone within the limits: text whole, a picture as data.
func preview(file *os.File, info fs.FileInfo, path string) (File, error) {
	if video, ok := videoTypes[strings.ToLower(filepath.Ext(path))]; ok {
		return File{Path: path, MediaType: video, Kind: "video", Size: info.Size(), Modified: info.ModTime().UnixNano()}, nil
	}
	extensionType := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	limit := int64(maxTextBytes)
	kind := "text"
	if strings.HasPrefix(extensionType, "image/") && extensionType != "image/svg+xml" {
		limit = maxImageBytes
		kind = "image"
	}
	if info.Size() > limit {
		return File{}, publicError(fmt.Sprintf("Workspace file exceeds the %d MB preview limit", limit/(1024*1024)))
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return File{}, publicError("Workspace file could not be read within the preview limit")
	}
	mediaType := extensionType
	if mediaType == "" {
		mediaType = http.DetectContentType(data)
	}
	mediaType = strings.Split(mediaType, ";")[0]
	if kind == "image" {
		if !strings.HasPrefix(mediaType, "image/") {
			return File{}, publicError("Workspace image type is not supported")
		}
		return File{
			Path: path, MediaType: mediaType, Kind: kind, Size: info.Size(),
			DataURL: "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(data),
		}, nil
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return File{}, publicError("Binary workspace files cannot be previewed")
	}
	return File{Path: path, MediaType: mediaType, Kind: kind, Text: string(data), Size: info.Size()}, nil
}

type boundedBuffer struct {
	buffer bytes.Buffer
	limit  int
	over   bool
}

func (b *boundedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	remaining := b.limit - b.buffer.Len()
	if remaining <= 0 {
		b.over = true
		return original, nil
	}
	if len(value) > remaining {
		value = value[:remaining]
		b.over = true
	}
	_, err := b.buffer.Write(value)
	return original, err
}

func gitEnvironment() []string {
	environment := make([]string, 0, len(os.Environ())+8)
	for _, value := range childenv.WithoutReleaseCredentials(os.Environ()) {
		key, _, _ := strings.Cut(value, "=")
		if strings.HasPrefix(key, "GIT_") {
			continue
		}
		environment = append(environment, value)
	}
	return append(environment,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PAGER=cat",
		"GIT_EXTERNAL_DIFF=",
		"LC_ALL=C",
	)
}

func runGit(parent context.Context, root string, limit int, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(parent, gitTimeout)
	defer cancel()
	select {
	case gitSlots <- struct{}{}:
		defer func() { <-gitSlots }()
	case <-ctx.Done():
		return "", -1, publicError("Git inspection timed out")
	}
	commandArgs := []string{
		"--literal-pathspecs",
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=/dev/null",
		"-c", "color.ui=false",
		"-c", "color.diff=false",
		"-c", "diff.ignoreSubmodules=all",
		"-c", "status.relativePaths=true",
		"-C", root,
	}
	commandArgs = append(commandArgs, args...)
	command := exec.CommandContext(ctx, "git", commandArgs...)
	command.Env = gitEnvironment()
	var output, stderr boundedBuffer
	output.limit = limit
	stderr.limit = 64 * 1024
	command.Stdout = &output
	command.Stderr = &stderr
	err := command.Run()
	if ctx.Err() != nil {
		return "", -1, publicError("Git inspection timed out")
	}
	if output.over || stderr.over {
		return "", -1, publicError("Git output exceeded the preview limit")
	}
	code := 0
	if err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			return "", -1, publicError("Git inspection could not start")
		}
		code = exitError.ExitCode()
	}
	return output.buffer.String(), code, nil
}

func GitStatusFor(ctx context.Context, workspace string) (GitStatus, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return GitStatus{}, err
	}
	root.Close()
	output, code, err := runGit(ctx, root.path, maxGitBytes,
		"status", "--porcelain=v1", "--branch", "-z", "--untracked-files=all", "--ignore-submodules=all", "--", ".")
	if err != nil {
		return GitStatus{}, err
	}
	if code != 0 {
		return GitStatus{Available: false, Files: []GitFile{}}, nil
	}
	parts := strings.Split(output, "\x00")
	status := GitStatus{Available: true, Files: []GitFile{}}
	for index := 0; index < len(parts); index++ {
		part := parts[index]
		if part == "" {
			continue
		}
		if strings.HasPrefix(part, "## ") {
			branch := strings.TrimPrefix(part, "## ")
			branch = strings.TrimPrefix(branch, "No commits yet on ")
			branch = strings.TrimPrefix(branch, "Initial commit on ")
			if before, _, found := strings.Cut(branch, "..."); found {
				branch = before
			}
			status.Branch = branch
			continue
		}
		if len(part) < 4 {
			continue
		}
		entry := GitFile{Status: part[:2], Path: filepath.ToSlash(part[3:])}
		if strings.ContainsAny(entry.Status, "RC") && index+1 < len(parts) {
			index++
			entry.OriginalPath = filepath.ToSlash(parts[index])
		}
		if len(status.Files) >= 2000 {
			status.Truncated = true
			continue
		}
		status.Files = append(status.Files, entry)
	}
	counts, countCode, countErr := runGit(
		ctx,
		root.path,
		128,
		"rev-list",
		"--left-right",
		"--count",
		"HEAD...@{upstream}",
	)
	if countErr != nil {
		return GitStatus{}, countErr
	}
	if countCode == 0 {
		var ahead, behind int
		if _, err := fmt.Sscanf(strings.TrimSpace(counts), "%d %d", &ahead, &behind); err == nil && ahead >= 0 && behind >= 0 {
			status.Ahead = &ahead
			status.Behind = &behind
		}
	}
	return status, nil
}

func GitDiffFor(ctx context.Context, workspace, path string) (GitDiff, error) {
	root, err := openWorkspace(workspace)
	if err != nil {
		return GitDiff{}, err
	}
	defer root.Close()
	path, err = safePath(path)
	if err != nil {
		return GitDiff{}, err
	}

	status, err := GitStatusFor(ctx, root.path)
	if err != nil {
		return GitDiff{}, err
	}
	if !status.Available {
		return GitDiff{}, publicError("Workspace is not inside a Git repository")
	}
	var changed *GitFile
	for index := range status.Files {
		if status.Files[index].Path == path {
			changed = &status.Files[index]
			break
		}
	}
	if changed == nil {
		return GitDiff{}, publicError("Workspace file is no longer reported as changed")
	}
	untracked := changed.Status == "??"
	if untracked {
		file, _, fileErr := root.regularFile(path)
		if fileErr != nil {
			return GitDiff{}, fileErr
		}
		_ = file.Close()
	}
	if untracked {
		output, code, runErr := runGit(ctx, root.path, maxDiffBytes,
			"diff", "--no-index", "--no-ext-diff", "--no-textconv", "--", "/dev/null", path)
		if runErr != nil {
			return GitDiff{}, runErr
		}
		if code != 0 && code != 1 {
			return GitDiff{}, publicError("Git diff could not be read")
		}
		return GitDiff{Path: path, Diff: output}, nil
	}

	staged, stagedCode, err := runGit(ctx, root.path, maxDiffBytes,
		"diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-renames", "--", path)
	if err != nil {
		return GitDiff{}, err
	}
	unstaged, unstagedCode, err := runGit(ctx, root.path, maxDiffBytes,
		"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--", path)
	if err != nil {
		return GitDiff{}, err
	}
	if stagedCode != 0 || unstagedCode != 0 {
		return GitDiff{}, publicError("Git diff could not be read")
	}
	combined := staged
	if combined != "" && unstaged != "" {
		combined += "\n"
	}
	combined += unstaged
	if len(combined) > maxDiffBytes {
		return GitDiff{}, publicError("Git diff exceeded the preview limit")
	}
	return GitDiff{Path: path, Diff: combined}, nil
}
