package agentmail

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const owner = "owner@example.com"

type fixture struct {
	t       *testing.T
	root    string
	offFlag string
	handler *Handler
	now     time.Time
	lookups int
	login   string
	lookErr error
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{t: t, root: filepath.Join(dir, "mail"), offFlag: filepath.Join(dir, "config", "whistle", "agent-mail-off"), login: owner, now: time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)}
	if err := os.MkdirAll(filepath.Join(f.root, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.handler = New(Options{
		Root:    f.root,
		OffFlag: f.offFlag,
		OwnerLogin: func() (string, error) {
			f.lookups++
			return f.login, f.lookErr
		},
		Now:    func() time.Time { return f.now },
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return f
}

func (f *fixture) post(sender string, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mail", strings.NewReader(body))
	if sender != "" {
		req.Header.Set("Tailscale-User-Login", sender)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func message(to, from, subject, body string) string {
	b, _ := json.Marshal(Message{To: to, From: from, Subject: subject, Body: body})
	return string(b)
}

func (f *fixture) inbox(session string) []string {
	f.t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, session, "inbox"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestTheOwnersOtherComputerDeliversIntoAPrivateInbox(t *testing.T) {
	f := newFixture(t)
	rec := f.post(owner, message("whistle-pre-w", "whistle@mb-mamalon", "ping", "Ask: reply with one line.\n"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d (%s), want 201", rec.Code, rec.Body)
	}
	names := f.inbox("whistle-pre-w")
	if len(names) != 1 || !strings.HasSuffix(names[0], "-from-whistle@mb-mamalon.md") || !strings.HasPrefix(names[0], "2026-12-03T080000Z-") {
		t.Fatalf("inbox = %v, want one message named <time>-<id>-from-whistle@mb-mamalon.md", names)
	}
	path := filepath.Join(f.root, "whistle-pre-w", "inbox", names[0])
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "---\nfrom: whistle@mb-mamalon\nto: whistle-pre-w\nsubject: ping\nsent: 2026-12-03T08:00:00Z\nreply-to: whistle@mb-mamalon\nsender-account: owner@example.com (checked by Tailscale)\n---\n\nAsk: reply with one line.\n"
	if string(content) != want {
		t.Fatalf("message =\n%s\nwant\n%s", content, want)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700, filepath.Join(f.root, "whistle-pre-w"): 0o700, f.root: 0o700} {
		info, err := os.Stat(p)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("%s mode = %v (%v), want %v", p, info.Mode().Perm(), err, mode)
		}
	}
}

func TestOnlyTheOwnersOwnAccountMayDeliver(t *testing.T) {
	for name, sender := range map[string]string{
		"not through Tailscale": "",
		"another account":       "someone-else@example.com",
	} {
		f := newFixture(t)
		rec := f.post(sender, message("a", "b@m", "s", "hello"))
		if rec.Code != http.StatusForbidden || f.inbox("a") != nil {
			t.Errorf("%s: status = %d, inbox = %v; want 403 and nothing delivered", name, rec.Code, f.inbox("a"))
		}
	}
}

func TestTheOwnersLoginMatchesWhateverItsCase(t *testing.T) {
	f := newFixture(t)
	if rec := f.post("Owner@Example.com", message("a", "b@m", "s", "hello")); rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
}

func TestAnOwnerWhoSignedInAgainIsLookedUpBeforeRefusing(t *testing.T) {
	f := newFixture(t)
	if rec := f.post(owner, message("a", "b@m", "s", "first")); rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	f.login = "new-owner@example.com"
	f.now = f.now.Add(time.Minute)
	if rec := f.post("new-owner@example.com", message("a", "b@m", "s", "second")); rec.Code != http.StatusCreated {
		t.Fatalf("after the owner changed: status = %d (%s), want 201", rec.Code, rec.Body)
	}
	if rec := f.post(owner, message("a", "b@m", "s", "third")); rec.Code != http.StatusForbidden {
		t.Fatalf("the old owner: status = %d, want 403", rec.Code)
	}
}

func TestWithoutTailscaleNothingIsAccepted(t *testing.T) {
	f := newFixture(t)
	f.login, f.lookErr = "", errors.New("Tailscale is not running")
	if rec := f.post(owner, message("a", "b@m", "s", "hello")); rec.Code != http.StatusServiceUnavailable || f.inbox("a") != nil {
		t.Fatalf("status = %d, want 503 and nothing delivered", rec.Code)
	}
}

func TestMailIsRefusedWhenOffOrNotSetUp(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Dir(f.offFlag), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.offFlag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := f.post(owner, message("a", "b@m", "s", "hello")); rec.Code != http.StatusForbidden || f.inbox("a") != nil {
		t.Fatalf("off: status = %d, want 403 and nothing delivered", rec.Code)
	}
	g := newFixture(t)
	if err := os.RemoveAll(filepath.Join(g.root, "bin")); err != nil {
		t.Fatal(err)
	}
	if rec := g.post(owner, message("a", "b@m", "s", "hello")); rec.Code != http.StatusNotFound || g.inbox("a") != nil {
		t.Fatalf("not set up: status = %d, want 404 and nothing delivered", rec.Code)
	}
}

func TestNamesThatCouldLeaveTheInboxAreRefused(t *testing.T) {
	cases := map[string]Message{
		"to with a slash":     {To: "../x", From: "b@m", Subject: "s", Body: "hi"},
		"to with dots":        {To: "a..b", From: "b@m", Subject: "s", Body: "hi"},
		"to hidden":           {To: ".x", From: "b@m", Subject: "s", Body: "hi"},
		"to with @":           {To: "a@m", From: "b@m", Subject: "s", Body: "hi"},
		"to with --":          {To: "a--b", From: "b@m", Subject: "s", Body: "hi"},
		"to empty":            {To: "", From: "b@m", Subject: "s", Body: "hi"},
		"to too long":         {To: strings.Repeat("a", 65), From: "b@m", Subject: "s", Body: "hi"},
		"to with a newline":   {To: "a\nb", From: "b@m", Subject: "s", Body: "hi"},
		"to with a backslash": {To: "a\\b", From: "b@m", Subject: "s", Body: "hi"},
		// A name with spaces that cannot become a mail name: no session would ever be told of it.
		"to dash then space":     {To: "-a b", From: "b@m", Subject: "s", Body: "hi"},
		"to only spaces":         {To: "   ", From: "b@m", Subject: "s", Body: "hi"},
		"from with two slashes":  {To: "a", From: "a/b/c@m", Subject: "s", Body: "hi"},
		"from, workspace hidden": {To: "a", From: ".w/c@m", Subject: "s", Body: "hi"},
		"to with two slashes":    {To: "w/a/b", From: "b@m", Subject: "s", Body: "hi"},
		"to, no workspace":       {To: "/a", From: "b@m", Subject: "s", Body: "hi"},
		"to, no name":            {To: "w/", From: "b@m", Subject: "s", Body: "hi"},
		"to, workspace with --":  {To: "w--x/a", From: "b@m", Subject: "s", Body: "hi"},
		"to, workspace with @":   {To: "w@m/a", From: "b@m", Subject: "s", Body: "hi"},
		"from with a dash first": {To: "a", From: "-b@m", Subject: "s", Body: "hi"},
		"from without host":      {To: "a", From: "b", Subject: "s", Body: "hi"},
		"from with bad host":     {To: "a", From: "b@M_X", Subject: "s", Body: "hi"},
		"subject two lines":      {To: "a", From: "b@m", Subject: "s\nx", Body: "hi"},
		"subject too long":       {To: "a", From: "b@m", Subject: strings.Repeat("s", 201), Body: "hi"},
		"no body":                {To: "a", From: "b@m", Subject: "s", Body: "  \n"},
	}
	for name, m := range cases {
		f := newFixture(t)
		b, _ := json.Marshal(m)
		if rec := f.post(owner, string(b)); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
		entries, _ := os.ReadDir(f.root)
		if len(entries) != 1 {
			t.Errorf("%s: something was written: %v", name, entries)
		}
	}
}

func TestOnlyAShortWellFormedMessageIsAccepted(t *testing.T) {
	f := newFixture(t)
	if rec := f.post(owner, message("a", "b@m", "s", strings.Repeat("x", MaxRequestBytes))); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("too long: status = %d, want 413", rec.Code)
	}
	if rec := f.post(owner, `{"to":"a","from":"b@m","subject":"s","body":"hi","run":"rm -rf"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown field: status = %d, want 400", rec.Code)
	}
	if rec := f.post(owner, `not json`); rec.Code != http.StatusBadRequest {
		t.Errorf("not JSON: status = %d, want 400", rec.Code)
	}
	if f.inbox("a") != nil {
		t.Errorf("something was delivered: %v", f.inbox("a"))
	}
}

func TestSecretsAreRefused(t *testing.T) {
	for _, body := range []string{
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"key AKIA" + strings.Repeat("Q", 16),
		"ghp_" + strings.Repeat("a", 36),
		"sk-ant-" + strings.Repeat("x", 24),
		"https://h.ts.net:8443/#label=x&setup=" + strings.Repeat("0", 32),
	} {
		f := newFixture(t)
		if rec := f.post(owner, message("a", "b@m", "s", body)); rec.Code != http.StatusUnprocessableEntity || f.inbox("a") != nil {
			t.Errorf("%.16s...: status = %d, want 422 and nothing delivered", body, rec.Code)
		}
	}
}

func TestAFloodIsCutOffEachMinute(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < PerMinute; i++ {
		if rec := f.post(owner, message("a", "b@m", "s", "hello")); rec.Code != http.StatusCreated {
			t.Fatalf("message %d: status = %d, want 201", i+1, rec.Code)
		}
	}
	if rec := f.post(owner, message("a", "b@m", "s", "one too many")); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("over the limit: status = %d, want 429", rec.Code)
	}
	f.now = f.now.Add(time.Minute)
	if rec := f.post(owner, message("a", "b@m", "s", "next minute")); rec.Code != http.StatusCreated {
		t.Fatalf("next minute: status = %d, want 201", rec.Code)
	}
	if n := len(f.inbox("a")); n != PerMinute+1 {
		t.Fatalf("inbox holds %d, want %d", n, PerMinute+1)
	}
}

func TestOnlyPostIsServed(t *testing.T) {
	f := newFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/mail", nil)
	req.Header.Set("Tailscale-User-Login", owner)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET: status = %d, want 405", rec.Code)
	}
}

// The sender hears whether a session here is told about the mail, so mail addressed to a name no
// session has is never left unsaid (4 Dec 2026: mail to "whistle" sat unread, its sender none the
// wiser). The answer waits a moment for the waker to mark a session whose folder is new.
func TestTheSenderHearsWhetherASessionIsTold(t *testing.T) {
	f := newFixture(t)
	marked := map[string]bool{"dev": true}
	asked := 0
	f.handler.opts.Wakes = func(session string) bool {
		asked++
		if session == "late" && asked > 2 {
			return true
		}
		return marked[session]
	}
	said := func(rec *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	rec := f.post(owner, message("dev", "b@m", "s", "hello"))
	if body := said(rec); rec.Code != http.StatusCreated || body["told"] != true || body["message"] != "delivered to dev; it is told as soon as it waits at an empty prompt" {
		t.Fatalf("a session the relay wakes: %d %v", rec.Code, body)
	}
	rec = f.post(owner, message("late", "b@m", "s", "hello"))
	if body := said(rec); body["told"] != true {
		t.Fatalf("a session marked a moment after delivery should count as told: %v", body)
	}
	rec = f.post(owner, message("nobody", "b@m", "s", "hello"))
	body := said(rec)
	if rec.Code != http.StatusCreated || body["told"] != false || !strings.Contains(body["message"].(string), "no single session on this computer has that address") {
		t.Fatalf("mail to a name no session has should still be delivered, and the sender told: %d %v", rec.Code, body)
	}
	if len(f.inbox("nobody")) != 1 {
		t.Fatal("it should still be in the inbox")
	}
}

// Mail sent to a tab's label reaches its mail name: "mn cli" is mn-cli, as whoami prints it.
func TestMailToATabsLabelReachesItsMailName(t *testing.T) {
	f := newFixture(t)
	rec := f.post(owner, message("mn cli", "build club 1@mb-mamalon", "s", "hello"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "delivered to mn-cli") {
		t.Fatalf("the sender should hear the name it went to: %s", rec.Body.String())
	}
	got := f.inbox("mn-cli")
	if len(got) != 1 || !strings.HasSuffix(got[0], "-from-build-club-1@mb-mamalon.md") {
		t.Fatalf("mn-cli inbox = %v", got)
	}
	if _, err := os.Stat(filepath.Join(f.root, "mn cli")); err == nil {
		t.Fatal("no folder with a space should be made: no relay tells one")
	}
}

func (f *fixture) names(sender string) (*httptest.ResponseRecorder, map[string]any) {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, NamesPath, nil)
	if sender != "" {
		req.Header.Set("Tailscale-User-Login", sender)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec, body
}

// The owner's other computers read the names this computer's relays tell, and nobody else does.
func TestTheOwnersOtherComputersReadTheNamesHere(t *testing.T) {
	f := newFixture(t)
	list := filepath.Join(f.root, ".sessions-main")
	if err := os.WriteFile(list, []byte("mn-cli\tclaude\tmn-cli\nwhistle-app\tclaude\twhistle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(list, f.now, f.now); err != nil {
		t.Fatal(err)
	}

	rec, body := f.names(owner)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	got, _ := json.Marshal(body["names"])
	if want := `[{"address":"mn-cli","folder":"mn-cli","kind":"claude","name":"mn-cli"},{"address":"whistle-app","folder":"whistle","kind":"claude","name":"whistle-app"}]`; string(got) != want {
		t.Fatalf("names = %s, want %s", got, want)
	}

	if rec, _ := f.names(""); rec.Code != http.StatusForbidden {
		t.Fatalf("without Tailscale: %d, want 403", rec.Code)
	}
	if rec, _ := f.names("someone@else"); rec.Code != http.StatusForbidden {
		t.Fatalf("another account: %d, want 403", rec.Code)
	}
	req := httptest.NewRequest(http.MethodPost, NamesPath, strings.NewReader("{}"))
	req.Header.Set("Tailscale-User-Login", owner)
	post := httptest.NewRecorder()
	f.handler.ServeHTTP(post, req)
	if post.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST to the names: %d, want 405", post.Code)
	}

	// No relay listing anything: an empty list, not null.
	if err := os.Remove(list); err != nil {
		t.Fatal(err)
	}
	if rec, body := f.names(owner); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"names":[]`) {
		t.Fatalf("no names: %d %v", rec.Code, body)
	}

	if err := os.MkdirAll(filepath.Dir(f.offFlag), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.offFlag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if rec, _ := f.names(owner); rec.Code != http.StatusForbidden {
		t.Fatalf("agent-mail off: %d, want 403", rec.Code)
	}
}

// Mail to an address from another computer waits in that address's folder, from a sender who
// gives its own address, and the sender hears whether the session there is told.
func TestMailToAnAddressReachesItsFolder(t *testing.T) {
	f := newFixture(t)
	marked := map[string]bool{"midnightDev--tech-mod-1": true}
	f.handler.opts.Wakes = func(folder string) bool { return marked[folder] }
	rec := f.post(owner, message("midnightDev/tech mod 1", "default/whistle app@mcbook-old", "hi", "hello"))
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusCreated || body["told"] != true || body["message"] != "delivered to midnightDev/tech-mod-1; it is told as soon as it waits at an empty prompt" {
		t.Fatalf("%d %v", rec.Code, body)
	}
	files := f.inbox("midnightDev--tech-mod-1")
	if len(files) != 1 || !strings.HasSuffix(files[0], "-from-default--whistle-app@mcbook-old.md") {
		t.Fatalf("inbox = %v", files)
	}
	data, err := os.ReadFile(filepath.Join(f.root, "midnightDev--tech-mod-1", "inbox", files[0]))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"from: default/whistle-app@mcbook-old\n", "to: midnightDev/tech-mod-1\n", "reply-to: default/whistle-app@mcbook-old\n"} {
		if !strings.Contains(string(data), line) {
			t.Fatalf("message lacks %q:\n%s", line, data)
		}
	}
	entries, _ := os.ReadDir(f.root)
	if len(entries) != 2 {
		t.Fatalf("written: %v, want bin and the address's folder only", entries)
	}
}

// The names say each session's workspace and address.
func TestTheNamesHereSayEachSessionsAddress(t *testing.T) {
	f := newFixture(t)
	list := filepath.Join(f.root, ".sessions-main")
	if err := os.WriteFile(list, []byte("# herdr /h.sock\n# workspace midnightDev\ntech-mod-1\tclaude\ttech\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(list, f.now, f.now); err != nil {
		t.Fatal(err)
	}
	_, body := f.names(owner)
	got, _ := json.Marshal(body["names"])
	if want := `[{"address":"midnightDev/tech-mod-1","folder":"tech","kind":"claude","name":"tech-mod-1","workspace":"midnightDev"}]`; string(got) != want {
		t.Fatalf("names = %s, want %s", got, want)
	}
}
