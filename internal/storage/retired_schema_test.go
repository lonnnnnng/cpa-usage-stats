package storage

import (
	"database/sql"
	"path/filepath"
	"testing"

	"cpa-usage-stats/internal/model"
)

func TestRetiredTableMigrationPreservesUsageAndReclaimsSpace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	addCachedUsage(t, s, "retained")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// 作者：long。模拟带大块终态正文的旧版库，升级必须只移除退役表并实际缩小文件。
	_, err = db.Exec(`CREATE TABLE request_lifecycle(request_id TEXT PRIMARY KEY, trace_id TEXT, metadata BLOB);
		CREATE INDEX idx_lifecycle_trace ON request_lifecycle(trace_id);
		INSERT INTO request_lifecycle VALUES ('retired', 'trace', zeroblob(2097152));
		PRAGMA user_version=1;`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	before := fileSize(path)
	for i := 0; i < 2; i++ {
		s, err = New(path)
		if err != nil {
			t.Fatal(err)
		}
		var objects, version, free int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE tbl_name='request_lifecycle'").Scan(&objects); err != nil || objects != 0 {
			t.Fatalf("retired objects=%d err=%v", objects, err)
		}
		if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
			t.Fatalf("version=%d err=%v", version, err)
		}
		if err := s.db.QueryRow("PRAGMA freelist_count").Scan(&free); err != nil || free != 0 {
			t.Fatalf("unreclaimed pages=%d err=%v", free, err)
		}
		v, err := s.GetSummary(model.UsageFilter{}, false)
		if err != nil || v.TotalRequests != 1 || v.TotalTokens != 10 {
			t.Fatalf("usage changed: %+v err=%v", v, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if after := fileSize(path); before-after < 1<<20 {
		t.Fatalf("space not reclaimed: before=%d after=%d", before, after)
	}
}

func TestFailedUsageCleanupKeepsSnapshot(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "retained")
	before, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER block_cleanup BEFORE DELETE ON usage_records BEGIN SELECT RAISE(ABORT,'synthetic failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteRange(nil, nil); err == nil {
		t.Fatal("expected failed deletion")
	}
	after, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil || after.TotalRequests != 1 || after.UpdatedAt != before.UpdatedAt {
		t.Fatalf("failed cleanup invalidated valid snapshot: %+v %v", after, err)
	}
}

func TestMigrationRetriesAfterBusyWALCheckpoint(t *testing.T) {
	s := cachedStore(t)
	addCachedUsage(t, s, "keep")
	if _, err := s.db.Exec(`CREATE TABLE request_lifecycle(request_id TEXT); INSERT INTO request_lifecycle VALUES('old'); PRAGMA user_version=1; PRAGMA busy_timeout=1;`); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", s.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	tx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRow("SELECT COUNT(*) FROM usage_records").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err = s.ensureSchema(); err == nil {
		t.Fatal("busy checkpoint marked migration successful")
	}
	var version int
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("version=%d err=%v", version, err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err = s.ensureSchema(); err != nil {
		t.Fatal(err)
	}
	if err = s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatalf("retry version=%d err=%v", version, err)
	}
	if err = s.db.QueryRow("SELECT COUNT(*) FROM usage_records").Scan(&count); err != nil || count != 1 {
		t.Fatal("migration lost usage")
	}
}

func TestFailedTriggerCleanupRollsBackPartialDeletion(t *testing.T) {
	s := cachedStore(t)
	for _, id := range []string{"first", "second", "third"} {
		addCachedUsage(t, s, id)
	}
	before, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec(`CREATE TRIGGER fail_second BEFORE DELETE ON usage_records WHEN OLD.request_id='second' BEGIN SELECT RAISE(FAIL,'synthetic partial failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DeleteRange(nil, nil); err == nil {
		t.Fatal("expected failure")
	}
	var count int
	if err = s.db.QueryRow("SELECT COUNT(*) FROM usage_records").Scan(&count); err != nil || count != 3 {
		t.Fatal("partial deletion persisted")
	}
	after, err := s.GetDashboard(model.UsageFilter{}, false, false)
	if err != nil || after.TotalRequests != 3 || after.UpdatedAt != before.UpdatedAt {
		t.Fatal("failed deletion changed cache")
	}
}
