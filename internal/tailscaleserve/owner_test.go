package tailscaleserve

import "testing"

func TestOwnerLoginIsTheAccountOfThisMachinesUser(t *testing.T) {
	status := []byte(`{"BackendState":"Running","Self":{"UserID":42},"User":{"42":{"LoginName":"owner@example.com"},"7":{"LoginName":"someone-else@example.com"}}}`)
	login, err := ownerLoginFromStatus(status)
	if err != nil || login != "owner@example.com" {
		t.Fatalf("login = %q, err = %v; want owner@example.com", login, err)
	}
}

func TestOwnerLoginNeedsTailscaleRunningAndAnOwner(t *testing.T) {
	for name, status := range map[string]string{
		"stopped":  `{"BackendState":"NeedsLogin","Self":{"UserID":42},"User":{"42":{"LoginName":"owner@example.com"}}}`,
		"no owner": `{"BackendState":"Running","Self":{"UserID":42},"User":{}}`,
		"invalid":  `not json`,
	} {
		if login, err := ownerLoginFromStatus([]byte(status)); err == nil {
			t.Errorf("%s: login = %q, want an error", name, login)
		}
	}
}
