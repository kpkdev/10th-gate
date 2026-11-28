package capabilities

import "testing"

func TestCheckRoleOnlyFailsKnownBrokenTransport(t *testing.T) {
	c := Cache{"architect": {Role: "architect", Endpoint: "http://e/v1", Model: "m", ChatOK: false, Error: "boom"}}
	if err := CheckRole(c, "architect", "http://e/v1", "m"); err == nil {
		t.Fatal("expected error")
	}
	if err := CheckRole(c, "architect", "http://other/v1", "m"); err != nil {
		t.Fatalf("different endpoint should be unknown: %v", err)
	}
	if err := CheckRole(c, "executor", "http://e/v1", "m"); err != nil {
		t.Fatalf("unknown role should be ignored: %v", err)
	}
}
