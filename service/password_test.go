package service

import (
	"strings"
	"testing"
)

func TestPasswordHashRoundTrip(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$") {
		t.Fatalf("want PHC argon2id, got %q", h)
	}
	if !VerifyPassword(h, "correct horse battery staple") {
		t.Fatal("valid password must verify")
	}
	if VerifyPassword(h, "wrong password") {
		t.Fatal("wrong password must not verify")
	}
	if VerifyPassword("not-a-phc-hash", "whatever") {
		t.Fatal("malformed hash must not verify")
	}
}

func TestValidatePasswordPolicy(t *testing.T) {
	if err := ValidatePasswordPolicy("alice", strings.Repeat("x", 11), 12); err == nil {
		t.Fatal("11 chars must be rejected when min=12")
	}
	if err := ValidatePasswordPolicy("alice", "alice", 12); err == nil {
		t.Fatal("password equal to username must be rejected")
	}
	if err := ValidatePasswordPolicy("alice", strings.Repeat("x", 12), 12); err != nil {
		t.Fatalf("12 chars must pass: %v", err)
	}
}

func TestGeneratePassword(t *testing.T) {
	a, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := GeneratePassword()
	if a == b || len(a) < 20 {
		t.Fatalf("generated passwords must be distinct and >=20 chars: %q %q", a, b)
	}
}
