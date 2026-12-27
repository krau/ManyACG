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
