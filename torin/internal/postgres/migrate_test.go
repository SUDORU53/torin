package postgres

import (
	"testing"
	"testing/fstest"
)

func TestParseMigrationName(t *testing.T) {
	cases := []struct {
		name      string
		wantOK    bool
		wantVer   int64
		wantMName string
	}{
		{"000001_init.up.sql", true, 1, "init"},
		{"000002_add_indexes.down.sql", true, 2, "add_indexes"},
		{"readme.md", false, 0, ""},
		{"init.up.sql", false, 0, ""},
		{"0_init.up.sql", false, 0, ""}, // version must be > 0 semantically; still parses as 0 -> rejected by caller
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v, n, ok := ParseMigrationName(tc.name)
			if tc.name == "0_init.up.sql" {
				// version 0 parses syntactically but ParseMigrationName rejects <=0.
				if ok {
					t.Fatalf("expected version 0 to be rejected")
				}
				return
			}
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && (v != tc.wantVer || n != tc.wantMName) {
				t.Fatalf("got (%d, %q), want (%d, %q)", v, n, tc.wantVer, tc.wantMName)
			}
		})
	}
}

func TestCollectMigrationsOrdersByVersion(t *testing.T) {
	fsys := fstest.MapFS{
		"000002_second.up.sql":   {Data: []byte("SELECT 1;")},
		"000002_second.down.sql": {Data: []byte("SELECT 1;")},
		"000001_first.up.sql":    {Data: []byte("SELECT 1;")},
		"000001_first.down.sql":  {Data: []byte("SELECT 1;")},
		"readme.md":              {Data: []byte("not a migration")},
	}

	migs, err := collectMigrations(fsys)
	if err != nil {
		t.Fatalf("collectMigrations() error = %v", err)
	}
	if len(migs) != 2 {
		t.Fatalf("len(migs) = %d, want 2", len(migs))
	}
	if migs[0].Version != 1 || migs[1].Version != 2 {
		t.Fatalf("migrations not ordered: %+v", migs)
	}
}

func TestCollectMigrationsRequiresDownPair(t *testing.T) {
	fsys := fstest.MapFS{
		"000001_first.up.sql": {Data: []byte("SELECT 1;")},
		// missing 000001_first.down.sql
	}
	if _, err := collectMigrations(fsys); err == nil {
		t.Fatal("expected error when .down.sql is missing")
	}
}

func TestCollectMigrationsRejectsDuplicateVersion(t *testing.T) {
	fsys := fstest.MapFS{
		"000001_first.up.sql":   {Data: []byte("SELECT 1;")},
		"000001_first.down.sql": {Data: []byte("SELECT 1;")},
		"000001_dup.up.sql":     {Data: []byte("SELECT 1;")},
		"000001_dup.down.sql":   {Data: []byte("SELECT 1;")},
	}
	if _, err := collectMigrations(fsys); err == nil {
		t.Fatal("expected error for duplicate version")
	}
}
