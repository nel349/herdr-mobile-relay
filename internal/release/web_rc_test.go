package release

import "testing"

// A release candidate's web build is checked like a release's: its version and its entry path
// carry -rc.N, and nothing else after the patch number is accepted.
func TestWebPatternsAcceptReleaseCandidates(t *testing.T) {
	for _, version := range []string{"0.25.8", "0.25.8-rc.1", "0.25.8-rc.12"} {
		if !webVersionPattern.MatchString(version) {
			t.Errorf("version %q refused", version)
		}
		entry := "builds/" + version + "-495-0123456789abcdef/index.html"
		if !webBuildEntryPattern.MatchString(entry) {
			t.Errorf("entry %q refused", entry)
		}
	}
	for _, version := range []string{"0.25", "0.25.8-rc", "0.25.8-rc.0", "0.25.8-rc.01", "0.25.8-beta.1", "0.25.8-rc.1-rc.2"} {
		if webVersionPattern.MatchString(version) {
			t.Errorf("version %q accepted", version)
		}
		if webBuildEntryPattern.MatchString("builds/" + version + "-495-0123456789abcdef/index.html") {
			t.Errorf("entry for %q accepted", version)
		}
	}
}
