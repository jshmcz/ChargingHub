package app

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/config"
)

// TestRealMigrationEndToEnd 用真实的 OpenDB 走一遍旧库升级路径。
//
// 这是 piles.secret 删除迁移的端到端验证：只测 migrateDropPileSecret 单函数
// 不足以覆盖「旧库 piles 表 secret 是 NOT NULL 无默认值、且新 schema 已不含该列」
// 的组合场景 —— 那种库里建桩的 INSERT 若还带 secret 会写不进去，
// 站点将完全无法新建充电桩。
func TestRealMigrationEndToEnd(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charginghub.db")

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	// 建一个 v1.8.0 形态的旧库：piles 带 secret NOT NULL 无默认值
	_, err = db.Exec(`CREATE TABLE piles(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tenant_id INTEGER NOT NULL,
		station_id INTEGER NOT NULL,
		device_no TEXT NOT NULL UNIQUE,
		secret TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'pending',
		notify_enabled INTEGER NOT NULL DEFAULT 1,
		last_seen_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO piles(tenant_id,station_id,device_no,secret,status,created_at)
		VALUES(1,10,'32068400000001','deadbeef','online','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	// 走真实的 openDB（会执行全部 schema + migrateColumns）
	db2, err := OpenDB(config.Config{DBPath: path, SecretKey: "test-secret-key-for-migration-only"})
	if err != nil {
		t.Fatalf("openDB on legacy db failed: %v", err)
	}
	defer db2.Close()

	// secret 列必须已删除
	exists, err := columnExists(db2, "piles", "secret")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("[legacy db] piles.secret exists = %v (want false)\n", exists)
	if exists {
		t.Fatalf("secret column should be dropped")
	}

	// 数据保留
	var dn, st string
	if err = db2.QueryRow(`SELECT device_no,status FROM piles WHERE id=1`).Scan(&dn, &st); err != nil {
		t.Fatalf("row lost: %v", err)
	}
	fmt.Printf("[legacy db] row preserved: device_no=%s status=%s\n", dn, st)

	// enabled 列已补齐且默认 1
	var en int
	_ = db2.QueryRow(`SELECT enabled FROM piles WHERE id=1`).Scan(&en)
	fmt.Printf("[legacy db] enabled = %d (want 1)\n", en)

	// 新建桩不带 secret 必须成功
	_, err = db2.Exec(`INSERT INTO piles(tenant_id,station_id,device_no,status,notify_enabled,created_at)
		VALUES(1,10,'32068400000002','pending',1,'2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatalf("insert without secret must work: %v", err)
	}
	fmt.Println("[legacy db] insert without secret OK")
}
