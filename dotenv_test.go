package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".env")
	content := `# comment
ADMIN_PASSWORD=hunter22
export PORT=9090
BASE_URL="https://passport.example.org"
QUOTED='a # not a comment'
INLINE=value # trailing comment
ALREADY=from-file

`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ADMIN_PASSWORD", "PORT", "BASE_URL", "QUOTED", "INLINE"} {
		t.Setenv(k, "") // registers cleanup
		os.Unsetenv(k)
	}
	t.Setenv("ALREADY", "from-env")

	if err := loadDotEnv(path); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"ADMIN_PASSWORD": "hunter22",
		"PORT":           "9090",
		"BASE_URL":       "https://passport.example.org",
		"QUOTED":         "a # not a comment",
		"INLINE":         "value",
		"ALREADY":        "from-env", // real env wins
	}
	for k, v := range want {
		if got := os.Getenv(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}

	if err := loadDotEnv(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("missing file should be ignored, got %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad")
	os.WriteFile(bad, []byte("NOEQUALS\n"), 0o600)
	if err := loadDotEnv(bad); err == nil {
		t.Error("expected error for malformed line")
	}
}
