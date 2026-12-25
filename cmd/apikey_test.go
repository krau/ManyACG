package cmd

import (
	"strings"
	"testing"

	"github.com/krau/ManyACG/internal/shared"
)

func TestParsePermissionList(t *testing.T) {
	perms, err := parsePermissionList("fetch_artwork, post_artwork, fetch_artwork")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(perms) != 2 || perms[0] != shared.PermissionFetchArtwork || perms[1] != shared.PermissionPostArtwork {
		t.Fatalf("unexpected perms: %v", perms)
	}
	if _, err := parsePermissionList("not_a_perm"); err == nil {
		t.Fatal("expected error for invalid permission")
	}
	if _, err := parsePermissionList(" , "); err == nil {
		t.Fatal("expected error for empty permission list")
	}
}

func TestComputeUpdatedQuotaSafety(t *testing.T) {
	// Reducing quota=10 by -10 must NOT accidentally grant unlimited (0).
	if _, err := computeUpdatedQuota(10, -10, false, false); err == nil {
		t.Fatal("expected error when delta reduces quota to 0")
	}
	// Delta on unlimited key must require --set.
	if _, err := computeUpdatedQuota(0, 10, false, false); err == nil {
		t.Fatal("expected error adding delta onto unlimited key")
	}
	// Normal positive/negative delta works.
	if got, err := computeUpdatedQuota(10, 5, false, false); err != nil || got != 15 {
		t.Fatalf("got %d err=%v, want 15", got, err)
	}
	if got, err := computeUpdatedQuota(10, -3, false, false); err != nil || got != 7 {
		t.Fatalf("got %d err=%v, want 7", got, err)
	}
	// --set and --unlimited work explicitly.
	if got, err := computeUpdatedQuota(0, 25, true, false); err != nil || got != 25 {
		t.Fatalf("got %d err=%v, want 25", got, err)
	}
	if got, err := computeUpdatedQuota(25, 0, false, true); err != nil || got != 0 {
		t.Fatalf("got %d err=%v, want 0", got, err)
	}
}

func TestValidateCustomGenerateAndMaskAPIKey(t *testing.T) {
	k, err := generateAPIKey()
	if err != nil {
		t.Fatalf("generateAPIKey failed: %v", err)
	}
	if !strings.HasPrefix(k, "macg_") || len(k) < 40 {
		t.Fatalf("unexpected generated key format: %q", k)
	}
	if err := validateCustomAPIKey(k); err != nil {
		t.Fatalf("generated key failed validation: %v", err)
	}
	if err := validateCustomAPIKey("short"); err == nil {
		t.Fatal("expected error for short custom key")
	}
	if err := validateCustomAPIKey("bad key with spaces"); err == nil {
		t.Fatal("expected error for key with whitespace")
	}
	masked := maskAPIKey(k)
	if !strings.Contains(masked, "...") || masked == k {
		t.Fatalf("unexpected masked key: %q", masked)
	}
	if maskAPIKey("short") != "****" {
		t.Fatalf("expected short key masked as ****, got %q", maskAPIKey("short"))
	}
	if maskAPIKey("12345678901") != "****" {
		t.Fatalf("expected 11-char key masked as ****, got %q", maskAPIKey("12345678901"))
	}
	if got := maskAPIKey("123456789012"); got != "12...12" {
		t.Fatalf("expected 12-char key masked as 12...12, got %q", got)
	}
	// Multi-byte UTF-8 safety.
	if got := maskAPIKey("测试密钥一二三四五六七八九十"); got != "测试...九十" {
		t.Fatalf("unexpected multibyte masked key: %q", got)
	}
}
