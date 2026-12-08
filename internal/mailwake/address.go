package mailwake

import "strings"

// A session's address is <workspace>/<name>: the workspace is the Herdr session it runs in
// (default, midnightDev), written as a mail name, and the name is its tab's mail name. Two
// sessions with one name in different Herdr sessions each have an address of their own, so
// each is told about its mail (7 Dec 2026: two sessions called midnight-city, one in default and
// one in midnightDev, and neither was told). A bare name still reaches the one session that has
// it.
//
// Mail for an address waits in the folder <workspace>--<name>: one level, like a bare name's,
// and "--" is in no mail name, so the folder reads back as one address only.

// FolderSeparator joins an address's workspace and name in its mail folder.
const FolderSeparator = "--"

// Address writes a session's address: <workspace>/<name>, or the name alone when the workspace
// is not known.
func Address(workspace, name string) string {
	if workspace == "" {
		return name
	}
	return workspace + "/" + name
}

// ParseAddress reads an address, or a bare name: each part a mail name as it is.
func ParseAddress(address string) (workspace, name string, ok bool) {
	workspace, name, qualified := strings.Cut(address, "/")
	if !qualified {
		workspace, name = "", address
	}
	if !validName(name) || qualified && !validName(workspace) {
		return "", "", false
	}
	return workspace, name, true
}

// Folder is the mail folder of an address, or "" when it is none.
func Folder(address string) string {
	workspace, name, ok := ParseAddress(address)
	if !ok {
		return ""
	}
	if workspace == "" {
		return name
	}
	return workspace + FolderSeparator + name
}

// FolderAddress reads the address a mail folder holds mail for.
func FolderAddress(folder string) (workspace, name string, ok bool) {
	cut := strings.LastIndex(folder, FolderSeparator)
	if cut < 0 {
		return "", folder, validName(folder)
	}
	workspace, name = folder[:cut], folder[cut+len(FolderSeparator):]
	if !validName(workspace) || !validName(name) {
		return "", "", false
	}
	return workspace, name, true
}

func validFolder(folder string) bool {
	_, _, ok := FolderAddress(folder)
	return ok
}

// validName is a mail name as it is: what MailName makes of it is itself.
func validName(name string) bool {
	return name != "" && MailName(name) == name
}

// WorkspaceName is the workspace part of the addresses of a Herdr session's sessions: its name
// as a mail name, or "" when it can be none.
func WorkspaceName(herdrSession string) string {
	return MailName(herdrSession)
}

// Address is the session's address, as whoami prints it there.
func (a Agent) Address() string {
	name := a.MailName()
	if name == "" {
		return ""
	}
	return Address(a.Workspace, name)
}
