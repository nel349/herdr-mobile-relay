package app

import (
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

// Making a folder changes the laptop: a read-only device is refused it, a controller is not.
func TestCreateDirectoryIsRefusedToReaders(t *testing.T) {
	action, known := protocol.ClassifyAction("create_directory")
	if !known || action.Class != protocol.ActionMutating || !action.Audited || !action.RequiresProtocol {
		t.Fatalf("unsafe action metadata: %+v", action)
	}
	for _, role := range []protocol.DeviceRole{protocol.RoleReader, protocol.RoleController} {
		err := authorizeAuthenticatedIdentity(transport.AuthenticatedIdentity{Role: string(role)}, true, action, "")
		if (err != nil) != (role == protocol.RoleReader) {
			t.Fatalf("role %s admission = %#v", role, err)
		}
	}
}
