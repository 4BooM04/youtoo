package syncer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateBrowserCookieSpec(t *testing.T) {
	valid := []string{
		"chrome",
		"chrome:Profile 1",
		"chrome+keychain:Default",
		"firefox:abc.default::Personal",
		"Brave:Default",
	}
	for _, spec := range valid {
		if err := ValidateBrowserCookieSpec(spec); err != nil {
			t.Fatalf("expected %q valid, got error: %v", spec, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"unknown:Default",
		"--exec=evil",
		"chrome\nfirefox",
	}
	for _, spec := range invalid {
		if err := ValidateBrowserCookieSpec(spec); err == nil {
			t.Fatalf("expected error for invalid spec %q", spec)
		}
	}
}

func TestValidateNetscapeCookies(t *testing.T) {
	valid := `# Netscape HTTP Cookie File
.youtube.com	TRUE	/	TRUE	1893456000	PREF	tz=Europe.Berlin
#HttpOnly_.youtube.com	TRUE	/	TRUE	1893456000	__Secure-3PSID	secretval
`
	count, hasAuth, err := ValidateNetscapeCookies([]byte(valid))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 2 || !hasAuth {
		t.Fatalf("expected count=2 hasAuth=true, got count=%d hasAuth=%v", count, hasAuth)
	}

	noAuth := ".example.com\tTRUE\t/\tFALSE\t1893456000\tfoo\tbar\n"
	count, hasAuth, err = ValidateNetscapeCookies([]byte(noAuth))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if count != 1 || hasAuth {
		t.Fatalf("expected count=1 hasAuth=false, got count=%d hasAuth=%v", count, hasAuth)
	}

	for _, bad := range []string{"", "# only comments\n", "not a netscape cookie file"} {
		if _, _, err := ValidateNetscapeCookies([]byte(bad)); err == nil {
			t.Fatalf("expected error for invalid content %q", bad)
		}
	}
}

func TestCookieFileCRUDAndTraversal(t *testing.T) {
	dir := t.TempDir()
	sample := "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t1893456000\tSAPISID\tabc123\n"

	info, err := SaveCookieFile(dir, "../account-1.cookies", []byte(sample))
	if err != nil {
		t.Fatalf("SaveCookieFile failed: %v", err)
	}
	if info.Name != "account-1.txt" || info.CookieCount != 1 || !info.HasYouTubeAuth {
		t.Fatalf("unexpected info: %+v", info)
	}

	st, err := os.Stat(filepath.Join(dir, info.Name))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", st.Mode().Perm())
	}

	list, err := ListCookieFiles(dir)
	if err != nil || len(list) != 1 || list[0].Name != "account-1.txt" {
		t.Fatalf("unexpected list: %+v err=%v", list, err)
	}

	if err := DeleteCookieFile(dir, "../evil.txt"); err == nil {
		t.Fatal("expected traversal delete to fail")
	}
	if err := DeleteCookieFile(dir, "account-1.txt"); err != nil {
		t.Fatalf("DeleteCookieFile failed: %v", err)
	}
	list, err = ListCookieFiles(dir)
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty list after delete, got %+v err=%v", list, err)
	}
}
