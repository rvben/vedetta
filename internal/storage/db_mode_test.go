package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The database holds session IDs: whoever reads one is signed in.
func TestDatabaseIsNotReadableByOtherAccounts(t *testing.T) {
	for _, existing := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "vedetta.db")
		if existing {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		db, err := New(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CreateSession(AuthSession{ID: "s", Username: "u", CSRFToken: "c", ExpiresAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		files, err := filepath.Glob(path + "*")
		if err != nil || len(files) < 2 {
			t.Fatalf("files %v, %v", files, err)
		}
		for _, name := range files {
			info, err := os.Stat(name)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm()&0o007 != 0 {
				t.Errorf("existing=%v: %s has mode %v", existing, filepath.Base(name), info.Mode())
			}
		}
		_ = db.Close()
	}
}
