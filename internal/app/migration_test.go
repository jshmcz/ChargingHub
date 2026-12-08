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

// TestPreAuthAndCommandTTLMigration 回归：余额预扣与指令有效期相关的列，
// 必须能在真实旧库上自动补齐，否则升级后写入会直接失败。
func TestPreAuthAndCommandTTLMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charginghub.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	// 旧形态：wallets 无冻结/授信列，stations 无预扣/透支列，orders 无预扣列，
	// device_commands 无有效期列。
	for _, ddl := range []string{
		`CREATE TABLE wallets(id INTEGER PRIMARY KEY AUTOINCREMENT,tenant_id INTEGER NOT NULL,tenant_user_id INTEGER NOT NULL,
			balance_cents INTEGER NOT NULL DEFAULT 0,status TEXT NOT NULL DEFAULT 'active',updated_at TEXT NOT NULL)`,
		`CREATE TABLE stations(id INTEGER PRIMARY KEY AUTOINCREMENT,tenant_id INTEGER NOT NULL,name TEXT NOT NULL DEFAULT '',
			address TEXT NOT NULL DEFAULT '',area_code TEXT NOT NULL DEFAULT '',area_name TEXT NOT NULL DEFAULT '',
			default_start_time TEXT NOT NULL DEFAULT '22:00',start_threshold_cents INTEGER NOT NULL DEFAULT 5000,
			stop_threshold_cents INTEGER NOT NULL DEFAULT 2000,warn_threshold_cents INTEGER NOT NULL DEFAULT 3000,
			settlement_timeout_hours INTEGER NOT NULL DEFAULT 24,price_cents_per_kwh INTEGER NOT NULL DEFAULT 150,
			service_fee_cents_per_kwh INTEGER NOT NULL DEFAULT 0,loss_percent REAL NOT NULL DEFAULT 0,
			tariff_mode TEXT NOT NULL DEFAULT 'flat',status TEXT NOT NULL DEFAULT 'active',created_at TEXT NOT NULL)`,
		`CREATE TABLE orders(id INTEGER PRIMARY KEY AUTOINCREMENT,tenant_id INTEGER NOT NULL,station_id INTEGER NOT NULL,
			gun_id INTEGER NOT NULL,tenant_user_id INTEGER NOT NULL,reservation_id INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'charging',start_at TEXT NOT NULL DEFAULT '',end_at TEXT NOT NULL DEFAULT '',
			settle_at TEXT NOT NULL DEFAULT '',energy_wh INTEGER NOT NULL DEFAULT 0,amount_cents INTEGER NOT NULL DEFAULT 0,
			energy_fee_cents INTEGER NOT NULL DEFAULT 0,service_fee_cents INTEGER NOT NULL DEFAULT 0,
			tariff_detail TEXT NOT NULL DEFAULT '',trade_no TEXT NOT NULL DEFAULT '',last_report_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL)`,
		`CREATE TABLE device_commands(id INTEGER PRIMARY KEY AUTOINCREMENT,device_no TEXT NOT NULL,
			gun_no INTEGER NOT NULL DEFAULT 0,gun_code TEXT NOT NULL DEFAULT '',command TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '',trade_no TEXT NOT NULL DEFAULT '',status TEXT NOT NULL DEFAULT 'pending',
			created_at TEXT NOT NULL,acked_at TEXT NOT NULL DEFAULT '')`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	// 一条升级前遗留的 pending 指令
	_, err = db.Exec(`INSERT INTO device_commands(device_no,command,payload,status,created_at) VALUES('32068400000001','START','1','pending','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()

	db2, err := OpenDB(config.Config{DBPath: path, SecretKey: "test-secret-key-for-migration-only"})
	if err != nil {
		t.Fatalf("OpenDB on legacy db failed: %v", err)
	}
	defer db2.Close()

	for _, c := range []struct{ table, col string }{
		{"wallets", "frozen_cents"}, {"wallets", "credit_limit_cents"},
		{"stations", "pre_auth_cents"}, {"stations", "max_overdraft_cents"},
		{"orders", "pre_auth_cents"}, {"orders", "pre_auth_released"},
		{"device_commands", "expires_at"},
	} {
		ok, err := columnExists(db2, c.table, c.col)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Fatalf("column %s.%s was not migrated", c.table, c.col)
		}
	}
	// 遗留 pending 指令必须被补上有效期，否则会在桩恢复联网时被执行
	var expires string
	if err = db2.QueryRow(`SELECT expires_at FROM device_commands WHERE command='START'`).Scan(&expires); err != nil {
		t.Fatal(err)
	}
	if expires == "" {
		t.Fatalf("legacy pending command must get an expiry, got empty")
	}
	fmt.Printf("[legacy db] legacy pending command expiry = %s\n", expires)
	t.Log("pre-auth + command TTL migration OK")
}
