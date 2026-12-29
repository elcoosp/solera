package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestClaimsGateFailsOnUnbackedClaim is the non-vacuity gate for the claims
// validator: a claim with no ledger row must fail, and a claim whose bound is
// violated must fail. A validator that always passes would fail this test.
func TestClaimsGateFailsOnUnbackedClaim(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger.jsonl")
	claims := filepath.Join(dir, "CLAIMS.md")

	if err := os.WriteFile(ledger, []byte(
		`{"benchmark":"BenchmarkThing","metric":"ns/op","value":42}`+"\n"), 0o600); err != nil {
		t.Fatalf("write ledger: %v", err)
	}
	if err := os.WriteFile(claims, []byte(
		"| claim | benchmark | metric | bound |\n|---|---|---|---|\n"+
			"| backed passes | BenchmarkThing | ns/op | <=100 |\n"+
			"| missing row fails | BenchmarkMissing | ns/op | <=100 |\n"+
			"| bound violated fails | BenchmarkThing | ns/op | <=10 |\n"), 0o600); err != nil {
		t.Fatalf("write claims: %v", err)
	}

	var out bytes.Buffer
	failed, total, err := validate(ledger, claims, &out)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if total != 3 {
		t.Fatalf("checked %d claims, want 3", total)
	}
	if failed != 2 {
		t.Fatalf("failed=%d, want 2 (missing row + violated bound)\n%s", failed, out.String())
	}
}

// TestClaimsGatePassesOnBackedClaims: the same validator returns 0 failures
// when every claim is backed and within bounds (so the failure above is not a
// blanket reject).
func TestClaimsGatePassesOnBackedClaims(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger.jsonl")
	claims := filepath.Join(dir, "CLAIMS.md")
	if err := os.WriteFile(ledger, []byte(
		`{"benchmark":"BenchmarkThing","metric":"records_per_sec","value":250000}`+"\n"), 0o600); err != nil {
		t.Fatalf("write ledger: %v", err)
	}
	if err := os.WriteFile(claims, []byte(
		"| claim | benchmark | metric | bound |\n|---|---|---|---|\n"+
			"| throughput | BenchmarkThing | records_per_sec | >=100000 |\n"), 0o600); err != nil {
		t.Fatalf("write claims: %v", err)
	}
	var out bytes.Buffer
	failed, total, err := validate(ledger, claims, &out)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if failed != 0 || total != 1 {
		t.Fatalf("failed=%d total=%d, want 0/1\n%s", failed, total, out.String())
	}
}
