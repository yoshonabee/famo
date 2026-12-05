//go:build darwin && cgo

package syncclient

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
)

// Touches the real login Keychain (test-only service name) and may show
// Keychain prompts, so it only runs on request:
//
//	FAMO_KEYCHAIN_TEST=1 go test ./internal/syncclient -run Keychain
func TestKeychainRoundTripAndLegacyMigration(t *testing.T) {
	if os.Getenv("FAMO_KEYCHAIN_TEST") != "1" {
		t.Skip("set FAMO_KEYCHAIN_TEST=1 to run the Keychain integration test")
	}
	service := fmt.Sprintf("Famo Test %d", os.Getpid())
	const account = "famo-test"
	t.Cleanup(func() { _ = keychainDelete(service, account) })
	if _, err := accessCredential(context.Background(), service, account); err == nil {
		t.Fatal("missing item should fail")
	}
	if err := keychainStore(service, account, "one"); err != nil {
		t.Skipf("Keychain unavailable: %v", err)
	}
	if err := keychainStore(service, account, "two"); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := accessCredential(context.Background(), service, account)
	if err != nil || got != "two" {
		t.Fatalf("read = %q, %v", got, err)
	}
	if _, owned, _ := keychainRead(service, account); !owned {
		t.Fatal("stored item should be marked as Famo-owned")
	}
	// Simulate an item created by another tool: no Famo marker.
	if err := keychainDelete(service, account); err != nil {
		t.Fatal(err)
	}
	if err := legacyAdd(t, service, account, "legacy"); err != nil {
		t.Skipf("cannot create legacy item: %v", err)
	}
	if _, owned, err := keychainRead(service, account); err != nil || owned {
		t.Fatalf("legacy item: owned=%v err=%v", owned, err)
	}
	got, err = accessCredential(context.Background(), service, account)
	if err != nil || got != "legacy" {
		t.Fatalf("legacy read = %q, %v", got, err)
	}
	if _, owned, err := keychainRead(service, account); err != nil || !owned {
		t.Fatalf("legacy item was not migrated: owned=%v err=%v", owned, err)
	}
}

// legacyAdd creates an item the way the old setup instructions did.
func legacyAdd(t *testing.T, service, account, secret string) error {
	t.Helper()
	return exec.Command("/usr/bin/security", "add-generic-password", "-s", service, "-a", account, "-w", secret).Run()
}
