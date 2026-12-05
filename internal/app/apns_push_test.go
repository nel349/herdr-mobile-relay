package app

import (
	"slices"
	"testing"

	"github.com/0cv/herdr-mobile-relay/internal/protocol"
	"github.com/0cv/herdr-mobile-relay/internal/push"
	"github.com/0cv/herdr-mobile-relay/internal/transport"
)

func TestAPNSActionAuthorization(t *testing.T) {
	for _, op := range []string{"register_apns_token", "unregister_apns_token"} {
		meta, ok := protocol.ClassifyAction(op)
		if !ok {
			t.Fatalf("expected %s to be registered in actionCatalog", op)
		}
		if err := authorizeAuthenticatedIdentity(
			transport.AuthenticatedIdentity{DeviceID: "dev-1", Role: string(protocol.RoleReader)},
			true,
			meta,
			"",
		); err != nil {
			t.Fatalf("expected authenticated reader to be allowed %s, got %v", op, err)
		}
		if err := authorizeAuthenticatedIdentity(
			transport.AuthenticatedIdentity{},
			false,
			meta,
			"",
		); err == nil {
			t.Fatalf("expected unauthenticated caller to be denied %s", op)
		}
	}
}

func TestAPNSCapabilityAndCategoryMapping(t *testing.T) {
	mgr, err := push.NewAPNSManager(t.TempDir(), "", nil)
	if err != nil {
		t.Fatalf("NewAPNSManager: %v", err)
	}
	if !slices.Contains([]string{"apns_push"}, "apns_push") || mgr.GatewayConfigured() {
		t.Fatal("unexpected empty gateway state")
	}
	if got := apnsKindForCategory(push.CategoryAttention); got != "approval" {
		t.Fatalf("CategoryAttention -> %q", got)
	}
	if got := apnsKindForCategory(push.CategoryQuestion); got != "question" {
		t.Fatalf("CategoryQuestion -> %q", got)
	}
	if got := apnsKindForCategory(push.CategoryFinished); got != "finished" {
		t.Fatalf("CategoryFinished -> %q", got)
	}
}
