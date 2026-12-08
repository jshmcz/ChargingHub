package app

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	_ "modernc.org/sqlite"
)

// newPileTestDB 建一张只含 piles 表的最小库，用于桩状态语义测试。
func newPileTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE piles(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tenant_id INTEGER NOT NULL,
		station_id INTEGER NOT NULL,
		device_no TEXT NOT NULL UNIQUE,
		status TEXT NOT NULL DEFAULT 'pending',
		enabled INTEGER NOT NULL DEFAULT 1,
		notify_enabled INTEGER NOT NULL DEFAULT 1,
		last_seen_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// TestUpdatePileEnabledDoesNotTouchDeviceStatus 回归：运营启停桩不能改写设备连通状态。
//
// 背景：piles.status 历史上同时承载「设备在线」与「运营启停」两种语义，
// H5 端把 status 写成 'active'/'disabled'，PC 端把 status 在 online/offline 间切，
// 两端互相覆盖，设备真实在线状态被运营态污染。修复后两个语义拆到
// status（设备态）与 enabled（运营态），启停只写 enabled。
func TestUpdatePileEnabledDoesNotTouchDeviceStatus(t *testing.T) {
	db := newPileTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,created_at)
		VALUES(1,1,10,'32068400000001','online',1,'2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	req := reqWithPath(http.MethodPut, "/api/piles/1", "id", "1", `{"enabled":false}`,
		Session{Role: "tenant_admin", TenantID: 1})
	rr := httptest.NewRecorder()
	a.updatePile(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d want 200, body=%s", rr.Code, rr.Body.String())
	}

	var status string
	var enabled int
	if err := db.QueryRow(`SELECT status,enabled FROM piles WHERE id=1`).Scan(&status, &enabled); err != nil {
		t.Fatal(err)
	}
	if enabled != 0 {
		t.Fatalf("enabled=%d want 0 (桩未被停用)", enabled)
	}
	if status != "online" {
		t.Fatalf("device status was overwritten: status=%q want \"online\"", status)
	}
	t.Log("pile enable/disable is decoupled from device status")
}

// TestUpdatePileRejectsIllegalStatus 回归：status 只接受白名单取值，非法值直接 400。
func TestUpdatePileRejectsIllegalStatus(t *testing.T) {
	db := newPileTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,created_at)
		VALUES(1,1,10,'32068400000001','online',1,'2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	req := reqWithPath(http.MethodPut, "/api/piles/1", "id", "1", `{"status":"随便写的"}`,
		Session{Role: "tenant_admin", TenantID: 1})
	rr := httptest.NewRecorder()
	a.updatePile(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400, body=%s", rr.Code, rr.Body.String())
	}
	var status string
	_ = db.QueryRow(`SELECT status FROM piles WHERE id=1`).Scan(&status)
	if status != "online" {
		t.Fatalf("illegal status was written to db: %q", status)
	}
	t.Log("illegal pile status rejected")
}

// TestUpdatePileLegacyStatusMapsToEnabled 回归：旧前端传 active/disabled 时
// 应被翻译成 enabled，而不是写进设备连通状态列。
func TestUpdatePileLegacyStatusMapsToEnabled(t *testing.T) {
	for _, tc := range []struct {
		legacy   string
		wantEnab int
	}{
		{"active", 1},
		{"disabled", 0},
	} {
		db := newPileTestDB(t)
		_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,created_at)
			VALUES(1,1,10,'32068400000001','online',1,'2026-01-01T00:00:00Z')`)

		a := &App{DB: db}
		req := reqWithPath(http.MethodPut, "/api/piles/1", "id", "1", `{"status":"`+tc.legacy+`"}`,
			Session{Role: "tenant_admin", TenantID: 1})
		rr := httptest.NewRecorder()
		a.updatePile(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("legacy status=%s status=%d want 200, body=%s", tc.legacy, rr.Code, rr.Body.String())
		}
		var status string
		var enabled int
		_ = db.QueryRow(`SELECT status,enabled FROM piles WHERE id=1`).Scan(&status, &enabled)
		if enabled != tc.wantEnab {
			t.Fatalf("legacy status=%s enabled=%d want %d", tc.legacy, enabled, tc.wantEnab)
		}
		if status != "online" {
			t.Fatalf("legacy status=%s overwrote device status: %q", tc.legacy, status)
		}
		db.Close()
	}
	t.Log("legacy status mapped to enabled")
}

// TestUpdatePileDeviceStatusIsIgnored 回归：运营即使传设备态 status，也不应改写 status 列。
func TestUpdatePileDeviceStatusIsIgnored(t *testing.T) {
	db := newPileTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,created_at)
		VALUES(1,1,10,'32068400000001','online',1,'2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	req := reqWithPath(http.MethodPut, "/api/piles/1", "id", "1", `{"status":"offline"}`,
		Session{Role: "tenant_admin", TenantID: 1})
	rr := httptest.NewRecorder()
	a.updatePile(rr, req)
	// 设备态被忽略后没有任何可更新字段，返回 400，且数据库不被改动。
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status=%d want 400, body=%s", rr.Code, rr.Body.String())
	}
	var status string
	_ = db.QueryRow(`SELECT status FROM piles WHERE id=1`).Scan(&status)
	if status != "online" {
		t.Fatalf("device status was manually changed: %q", status)
	}
	t.Log("manual device status write ignored")
}

// TestMigratePileStatusSemantics 回归：旧库里的运营态 status 必须被拆分归位。
func TestMigratePileStatusSemantics(t *testing.T) {
	db := newPileTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,created_at) VALUES
		(1,1,10,'32068400000001','active',1,'2026-01-01T00:00:00Z'),
		(2,1,10,'32068400000002','disabled',1,'2026-01-01T00:00:00Z'),
		(3,1,10,'32068400000003','online',1,'2026-01-01T00:00:00Z'),
		(4,1,10,'32068400000004','offline',1,'2026-01-01T00:00:00Z'),
		(5,1,10,'32068400000005','pending',1,'2026-01-01T00:00:00Z')`)

	if err := migratePileStatusSemantics(db); err != nil {
		t.Fatal(err)
	}

	type row struct {
		status  string
		enabled int
	}
	want := map[int64]row{
		1: {"pending", 1}, // active → 启用 + 设备态回落
		2: {"pending", 0}, // disabled → 停用 + 设备态回落
		3: {"online", 1},  // 设备态原样保留
		4: {"offline", 1},
		5: {"pending", 1},
	}
	for id, w := range want {
		var got row
		if err := db.QueryRow(`SELECT status,enabled FROM piles WHERE id=?`, id).Scan(&got.status, &got.enabled); err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Fatalf("pile %d got status=%q enabled=%d, want status=%q enabled=%d",
				id, got.status, got.enabled, w.status, w.enabled)
		}
	}
	t.Log("legacy pile status semantics migrated")
}

// TestMigrateDropPileSecret 回归：旧库的 piles.secret 列必须被真正删掉。
//
// 云快充 V1.6 登录帧（0x01）只有桩编号与 CRC，没有设备密钥概念，
// piles.secret 从来没有协议含义，却一直躺在库里并被接口回显，
// 容易让人误以为桩端需要配置它。
//
// 该列是 NOT NULL 且无默认值：只改代码不删列的话，旧库的 INSERT
// 会因缺列直接报错，站点全部无法建桩。因此迁移必须真正 DROP COLUMN。
func TestMigrateDropPileSecret(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 构造旧库结构：secret 是 NOT NULL 无默认值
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

	if err = migrateDropPileSecret(db); err != nil {
		t.Fatalf("migrateDropPileSecret: %v", err)
	}

	// 列必须已不存在
	exists, err := columnExists(db, "piles", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatalf("piles.secret should have been dropped")
	}

	// 原有数据必须完整保留
	var deviceNo, status string
	err = db.QueryRow(`SELECT device_no,status FROM piles WHERE id=1`).Scan(&deviceNo, &status)
	if err != nil {
		t.Fatalf("row lost after drop column: %v", err)
	}
	if deviceNo != "32068400000001" || status != "online" {
		t.Fatalf("row corrupted: device_no=%q status=%q", deviceNo, status)
	}

	// 新库（本来就没有 secret 列）重复执行必须幂等
	if err = migrateDropPileSecret(db); err != nil {
		t.Fatalf("migrateDropPileSecret should be idempotent: %v", err)
	}

	// 删列后 INSERT 不带 secret 必须成功
	_, err = db.Exec(`INSERT INTO piles(tenant_id,station_id,device_no,status,created_at)
		VALUES(1,10,'32068400000002','pending','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatalf("insert without secret must work after migration: %v", err)
	}
}
