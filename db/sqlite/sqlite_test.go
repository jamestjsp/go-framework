package sqlite_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
)

func TestCommitRejectedClassification(t *testing.T) {
	classifier, ok := sqlite.Driver.(interface{ CommitRejected(error) bool })
	if !ok {
		t.Fatal("sqlite.Driver does not implement CommitRejected")
	}

	if classifier.CommitRejected(errors.New("plain error")) {
		t.Error("plain error: CommitRejected = true, want false")
	}

	// Verify a real *sqlite.Error from constraint violation is classified as rejected.
	conn, err := db.Open(db.Config{URL: "sqlite::memory:"}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	if _, err := conn.Exec(t.Context(), "create table t (id integer primary key)"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(t.Context(), "insert into t (id) values (1)"); err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(t.Context(), "insert into t (id) values (1)")
	if !classifier.CommitRejected(err) {
		t.Errorf("constraint error (%v): CommitRejected = false, want true", err)
	}
}

func TestOpenPassesFileURIsToSQLite(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(db.Config{URL: "sqlite:file:" + dir + "/a%3Fb.sqlite", BasePath: dir}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.Exec(t.Context(), "create table t (id integer primary key)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a?b.sqlite")); err != nil {
		t.Fatal(err)
	}

	t.Run("schema dump", func(t *testing.T) {
		if _, err := exec.LookPath("sqlite3"); err != nil {
			t.Skip("sqlite3 isn't installed")
		}
		path := filepath.Join(dir, "schema.sql")
		if err := conn.DumpSchema(t.Context(), path, true); err != nil {
			t.Fatal(err)
		}
		if dump, err := os.ReadFile(path); err != nil || !strings.Contains(string(dump), "CREATE TABLE t(") {
			t.Errorf("schema dump = %q (%v), want table t", dump, err)
		}
	})
}
