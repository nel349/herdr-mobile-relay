package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// Why a new folder was not made, in words a phone can show.
var (
	ErrFolderName    = errors.New("A folder name cannot be empty, start with a dot, or hold a slash")
	ErrFolderOutside = errors.New("Folders can only be made inside the home folder")
	ErrFolderExists  = errors.New("A folder or file with that name is already there")
)

// maxFolderName is the most bytes a name may take; the file system allows 255.
const maxFolderName = 255

// CreateDirectory makes one new, empty folder called name inside parent, and lists it. Parent
// is resolved as ListDirectories resolves a path, and must be the home folder or inside it.
// The folder is made through an os.Root opened on home, so neither the parent nor a link in
// it can lead outside. Nothing that is there already is touched: a name in use is refused.
func CreateDirectory(parent, name, home string) (DirListing, error) {
	if !validFolderName(name) {
		return DirListing{}, ErrFolderName
	}
	home = filepath.Clean(home)
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	if parent == "" {
		parent = home
	}
	parent = filepath.Clean(parent)
	if !filepath.IsAbs(parent) {
		parent = filepath.Join(home, parent)
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return DirListing{}, ErrFolderOutside
	}
	relative, err := filepath.Rel(home, resolved)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return DirListing{}, ErrFolderOutside
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return DirListing{}, err
	}
	defer root.Close()
	if err := root.Mkdir(filepath.Join(relative, name), 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return DirListing{}, ErrFolderExists
		}
		return DirListing{}, ErrFolderOutside
	}
	return ListDirectories(filepath.Join(resolved, name), home), nil
}

func validFolderName(name string) bool {
	if name == "" || len(name) > maxFolderName || strings.HasPrefix(name, ".") || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if r == '/' || r == '\\' || r == 0 || unicode.IsControl(r) {
			return false
		}
	}
	return true
}
