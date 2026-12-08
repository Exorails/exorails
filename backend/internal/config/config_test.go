package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var clearedVars = []string{"PDFIUM_CACHE_DIR", "APP_ENV", "MAIL_FROM", "SELF_HOSTED"}

func base(t *testing.T) {
	t.Helper()
	for _, v := range clearedVars {
		t.Setenv(v, "")
	}
	t.Setenv("DATABASE_URL", "postgres://exorails@127.0.0.1:55432/exorails")
	t.Setenv("VAULT_MASTER_KEY", "KioqKioqKioqKioqKioqKioqKioqKioqKioqKioqKio=")
}

func TestDefaults(t *testing.T) {
	base(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if !c.SelfHosted {
		t.Fatal("expected SELF_HOSTED to default to true")
	}
	if !strings.Contains(c.MailFrom, "Exorails") {
		t.Fatalf("mail from: %q", c.MailFrom)
	}
	if c.PDFiumCacheDir != filepath.Join(os.TempDir(), "exorails-pdfium") {
		t.Fatalf("pdfium: %q", c.PDFiumCacheDir)
	}
}

func TestPDFiumCacheDir(t *testing.T) {
	for val, want := range map[string]string{"off": "", "/var/cache/pdfium/": "/var/cache/pdfium"} {
		base(t)
		t.Setenv("PDFIUM_CACHE_DIR", val)
		c, err := Load()
		if err != nil || c.PDFiumCacheDir != want {
			t.Fatalf("%q: %q %v", val, c.PDFiumCacheDir, err)
		}
	}
	base(t)
	t.Setenv("PDFIUM_CACHE_DIR", "relative/dir")
	if _, err := Load(); err == nil {
		t.Fatal("a relative directory was accepted")
	}
}
