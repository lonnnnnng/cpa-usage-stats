package plugin

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"cpa-usage-stats/internal/config"
	"cpa-usage-stats/internal/model"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

func TestUsageReportsFullQueueAndUnavailableWorker(t *testing.T) {
	p := &Instance{}
	defer p.handleShutdown()
	cfg := config.DefaultConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "usage.db")
	cfg.RetentionDays = 0
	cfg.BatchSize = 1
	cfg.ChannelSize = 1
	if err := p.apply(cfg); err != nil {
		t.Fatal(err)
	}
	// 作者：long。用独立写事务阻塞落盘，让队列必然饱和，不依赖定时sleep抢执行顺序。
	db, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("ROLLBACK")
	full := false
	for i := 0; i < 10; i++ {
		err := callV2(t, p, "usage.handle", model.UsageRecord{RequestID: string(rune('0' + i))}, nil)
		if err != nil {
			var rpcErr *pluginabi.Error
			if !errors.As(err, &rpcErr) || rpcErr.Code != "usage_queue_full" {
				t.Fatalf("unexpected usage error: %v", err)
			}
			full = true
			break
		}
	}
	if !full {
		t.Fatal("full queue acknowledged as success")
	}
	if _, err := db.Exec("ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	p.handleQuiesce()
	err = callV2(t, p, "usage.handle", model.UsageRecord{RequestID: "after-stop"}, nil)
	var rpcErr *pluginabi.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != "usage_unavailable" {
		t.Fatalf("unavailable=%v", err)
	}
}

func TestRetiredCallbackIsNotRegistered(t *testing.T) {
	p := &Instance{}
	defer p.handleShutdown()
	cfg := []byte("db_path: " + filepath.Join(t.TempDir(), "usage.db") + "\nretention_days: 0\n")
	var reg registerResponse
	if err := callV2(t, p, "plugin.register", registerRequest{ConfigYAML: cfg, SchemaVersion: rpcSchema}, &reg); err != nil {
		t.Fatalf("register: %v", err)
	}
	if reg.Capabilities["request_lifecycle_plugin"] || !reg.Capabilities["usage_plugin"] {
		t.Fatal("unexpected capabilities")
	}
	err := callV2(t, p, "request.complete", struct{}{}, nil)
	var rpcErr *pluginabi.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != "unknown_method" {
		t.Fatalf("retired callback accepted: %v", err)
	}
}
