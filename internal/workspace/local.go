package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Places under the home folder whose files are never sent to the phone, however a reply names
// them: keys, logins, and the relay's and Whistle's own credentials (19 Nov 2026).
var refusedUnderHome = []string{
	".ssh", ".aws", ".gnupg", ".config/gh", "Library/Keychains",
	".config/herdr/plugins", ".config/whistle", ".local/share/herdr-mobile-relay",
}

// Files refused wherever they are, by name.
var refusedNames = map[string]bool{".credentials.json": true, ".netrc": true, ".git-credentials": true}

// LocalFile reads one file a reply names, wherever it is on the laptop (19 Nov 2026: replies name
// files in the repos beside a session's folder, and those were never links). An absolute path or
// one under "~" is read as it is; a relative one is looked for in the session's folder, then in
// each folder above it up to home. Read only, regular files only, the same limits as a workspace
// file, and nothing in a place that holds keys or logins.
func LocalFile(workspace, said, home string) (File, error) {
	root, file, info, path, err := openLocal(workspace, said, home)
	if err != nil {
		return File{}, err
	}
	defer root.Close()
	defer file.Close()
	return preview(file, info, path)
}

// LocalFilePart reads one part of a video a reply names, with the same refusals as LocalFile.
func LocalFilePart(workspace, said, home string, offset int64, length int) (FilePart, error) {
	root, file, info, path, err := openLocal(workspace, said, home)
	if err != nil {
		return FilePart{}, err
	}
	defer root.Close()
	defer file.Close()
	return part(file, info, path, offset, length)
}

// openLocal opens the file a reply names, refusing places that hold keys, before and after links.
func openLocal(workspace, said, home string) (*rootContext, *os.File, fs.FileInfo, string, error) {
	path, err := locate(workspace, said, home)
	if err != nil {
		return nil, nil, nil, "", err
	}
	if refused(path, home) {
		return nil, nil, nil, "", publicError("Local file is not shared")
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, nil, nil, "", publicError("Local file was not found")
	}
	if refused(real, home) {
		return nil, nil, nil, "", publicError("Local file is not shared")
	}
	root, err := openWorkspace(filepath.Dir(path))
	if err != nil {
		return nil, nil, nil, "", publicError("Local file was not found")
	}
	file, info, err := root.regularFile(filepath.Base(path))
	if err != nil {
		root.Close()
		return nil, nil, nil, "", err
	}
	return root, file, info, path, nil
}

// locate finds the file a reply names: the first candidate that exists.
func locate(workspace, said, home string) (string, error) {
	said = strings.TrimSpace(said)
	if said == "" {
		return "", publicError("Local file path is missing")
	}
	if said == "~" || strings.HasPrefix(said, "~/") {
		if home == "" {
			return "", publicError("Local file was not found")
		}
		said = filepath.Join(home, strings.TrimPrefix(said, "~"))
	}
	if filepath.IsAbs(said) {
		path := filepath.Clean(said)
		if _, err := os.Lstat(path); err != nil {
			return "", publicError("Local file was not found")
		}
		return path, nil
	}
	if strings.TrimSpace(workspace) == "" {
		return "", publicError("Local file was not found")
	}
	folder := filepath.Clean(workspace)
	stop := filepath.Clean(home)
	for {
		path := filepath.Join(folder, said)
		if _, err := os.Lstat(path); err == nil {
			return path, nil
		}
		if folder == stop || home == "" || !within(folder, stop) {
			break
		}
		folder = filepath.Dir(folder)
	}
	return "", publicError("Local file was not found")
}

func refused(path, home string) bool {
	if refusedNames[filepath.Base(path)] || filepath.Base(path) == ".env" || strings.HasPrefix(filepath.Base(path), ".env.") {
		return true
	}
	if home == "" {
		return false
	}
	for _, place := range refusedUnderHome {
		if within(path, filepath.Join(home, place)) {
			return true
		}
	}
	return false
}

// within says whether path is folder or inside it.
func within(path, folder string) bool {
	relative, err := filepath.Rel(folder, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, "../") && !filepath.IsAbs(relative)
}
