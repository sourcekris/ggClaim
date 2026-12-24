package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sourcekris/ggClaim/internal/store"
)

func TestConfigHistoryAndDPAPIVault(t *testing.T) {
	dir := t.TempDir()
	mgr, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Config persistence.
	cfg := mgr.Config()
	cfg.IntervalHours = 12
	cfg.StartWithWindows = true
	if _, err := mgr.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	// Claim history upsert + status preservation.
	err = mgr.RecordClaim(store.ClaimResult{
		Game:    store.Game{ID: "control", Store: store.StoreEpic, Title: "Control", URL: "https://store.epicgames.com/p/control"},
		Account: "sourcekris",
		Status:  store.StatusClaimed,
		Message: "Claimed",
	})
	if err != nil {
		t.Fatalf("RecordClaim: %v", err)
	}
	// Re-recording as existed must preserve claimed.
	err = mgr.RecordClaim(store.ClaimResult{
		Game:    store.Game{ID: "control", Store: store.StoreEpic, Title: "Control"},
		Account: "sourcekris",
		Status:  store.StatusInLibrary,
	})
	if err != nil {
		t.Fatalf("RecordClaim update: %v", err)
	}
	if st, ok := mgr.LookupStatus(store.StoreEpic, "control", "Control"); !ok || st != store.StatusClaimed {
		t.Fatalf("got status=%q ok=%v, want claimed", st, ok)
	}

	// Real Windows DPAPI encrypt/decrypt round-trip and no plaintext on disk.
	wantCreds := store.Credentials{
		Email:       "gamer@example.com",
		Password:    "S3cr3t!Pass",
		OTPSecret:   "JBSWY3DPEHPK3PXP",
		ParentalPIN: "1234",
	}
	if _, err := mgr.SaveCredentials(store.StoreEpic, wantCreds); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	rawVault, err := os.ReadFile(filepath.Join(dir, "vault.json"))
	if err != nil {
		t.Fatalf("read vault.json: %v", err)
	}
	if strings.Contains(string(rawVault), "S3cr3t!Pass") || strings.Contains(string(rawVault), "JBSWY3DPEHPK3PXP") {
		t.Fatalf("vault.json leaked plaintext secrets!")
	}

	// Re-open fresh manager from disk and verify everything survives restart.
	mgr2, err := Open(dir)
	if err != nil {
		t.Fatalf("Re-open: %v", err)
	}
	if mgr2.Config().IntervalHours != 12 || !mgr2.Config().StartWithWindows {
		t.Fatalf("config did not persist: %+v", mgr2.Config())
	}
	gotCreds, err := mgr2.LoadCredentials(store.StoreEpic)
	if err != nil {
		t.Fatalf("LoadCredentials: %v", err)
	}
	if gotCreds != wantCreds {
		t.Fatalf("DPAPI round-trip mismatch: got %+v, want %+v", gotCreds, wantCreds)
	}

	// Export history.
	exportPath, err := mgr2.ExportHistory()
	if err != nil {
		t.Fatalf("ExportHistory: %v", err)
	}
	if _, err := os.Stat(exportPath); err != nil {
		t.Fatalf("exported file missing: %v", err)
	}

	// Clear credentials.
	if err := mgr2.ClearCredentials(store.StoreEpic); err != nil {
		t.Fatalf("ClearCredentials: %v", err)
	}
	cleared, err := mgr2.LoadCredentials(store.StoreEpic)
	if err != nil || cleared.Email != "" || cleared.Password != "" {
		t.Fatalf("expected cleared creds, got %+v err=%v", cleared, err)
	}
}

func TestGenerateTOTP_RFC6238(t *testing.T) {
	// RFC 6238 Appendix B SHA-1 test secret "12345678901234567890" -> Base32: GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ
	secret := "GEZD GNBV GY3T QOJQ GEZD GNBV GY3T QOJQ"
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},         // 94287082 mod 10^6
		{1111111109, "081804"}, // 07081804 mod 10^6
		{1111111111, "050471"}, // 14050471 mod 10^6
		{1234567890, "005924"}, // 89005924 mod 10^6
		{2000000000, "279037"}, // 69279037 mod 10^6
	}
	for _, tc := range cases {
		got, err := GenerateTOTP(secret, time.Unix(tc.unix, 0).UTC())
		if err != nil {
			t.Fatalf("unix=%d: %v", tc.unix, err)
		}
		if got != tc.want {
			t.Errorf("unix=%d: got %s, want %s", tc.unix, got, tc.want)
		}
	}
}

func TestMaskEmail(t *testing.T) {
	if got := MaskEmail("sourcekris@example.com"); got != "so***@example.com" {
		t.Errorf("got %q", got)
	}
	if got := MaskEmail("a@b.com"); got != "a***@b.com" {
		t.Errorf("got %q", got)
	}
}
