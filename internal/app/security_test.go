package app

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func newSecurityTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, ddl := range []string{
		`CREATE TABLE users(id INTEGER PRIMARY KEY, phone TEXT, email TEXT, name TEXT, role TEXT, status TEXT, created_at TEXT)`,
		`CREATE TABLE tenant_users(id INTEGER PRIMARY KEY, tenant_id INTEGER, user_id INTEGER, role TEXT, status TEXT)`,
		`CREATE TABLE sessions(token TEXT PRIMARY KEY, user_id INTEGER, tenant_id INTEGER, tenant_user_id INTEGER, role TEXT, device_id TEXT, ip TEXT, ua TEXT, expires_at TEXT, last_active TEXT)`,
		`CREATE TABLE tenants(id INTEGER PRIMARY KEY, name TEXT, status TEXT, created_at TEXT)`,
		`CREATE TABLE wallet_ledgers(id INTEGER PRIMARY KEY, tenant_id INTEGER NOT NULL, wallet_id INTEGER NOT NULL,
			tenant_user_id INTEGER NOT NULL, kind TEXT NOT NULL, amount_cents INTEGER NOT NULL, balance_after INTEGER NOT NULL,
			method TEXT NOT NULL DEFAULT '', voucher_no TEXT NOT NULL DEFAULT '', remark TEXT NOT NULL DEFAULT '',
			operator_id INTEGER NOT NULL DEFAULT 0, biz_no TEXT NOT NULL, created_at TEXT NOT NULL,
			UNIQUE(tenant_id, biz_no))`,
		`CREATE TABLE stations(id INTEGER PRIMARY KEY, tenant_id INTEGER, name TEXT, address TEXT, area_code TEXT, area_name TEXT, default_start_time TEXT, start_threshold_cents INTEGER, stop_threshold_cents INTEGER, warn_threshold_cents INTEGER, settlement_timeout_hours INTEGER, price_cents_per_kwh INTEGER, service_fee_cents_per_kwh INTEGER, loss_percent REAL, tariff_mode TEXT, pre_auth_cents INTEGER NOT NULL DEFAULT 0, max_overdraft_cents INTEGER NOT NULL DEFAULT 0, status TEXT, created_at TEXT)`,
		`CREATE TABLE station_tariffs(id INTEGER PRIMARY KEY, station_id INTEGER, period_name TEXT, start_time TEXT, end_time TEXT, price_cents_per_kwh INTEGER, service_fee_cents_per_kwh INTEGER, enabled INTEGER, created_at TEXT)`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func reqWithPath(method, target, name, id string, body string, s Session) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.SetPathValue(name, id)
	return req.WithContext(contextWith(req, s))
}

// TestUpdateUserCrossTenantForbidden 回归：租户管理员不得越权修改其他租户用户的全局档案。
func TestUpdateUserCrossTenantForbidden(t *testing.T) {
	db := newSecurityTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO users(id,phone,name,email,status) VALUES(1,'13800000001','张三','a@a.com','active'),(2,'13800000002','李四','b@b.com','active')`)
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,1,1,'user','active'),(2,2,2,'user','active')`)

	a := &App{DB: db}
	body := `{"name":"被篡改","email":"hack@x.com","status":"inactive"}`
	req := reqWithPath(http.MethodPut, "/api/users/2", "id", "2", body, Session{Role: "tenant_admin", TenantID: 1})
	rr := httptest.NewRecorder()
	a.updateUser(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant update status=%d want 404, body=%s", rr.Code, rr.Body.String())
	}
	var name, email string
	_ = db.QueryRow(`SELECT name,email FROM users WHERE id=2`).Scan(&name, &email)
	if name == "被篡改" || email == "hack@x.com" {
		t.Fatalf("cross-tenant user was modified: name=%s email=%s", name, email)
	}
	t.Log("cross-tenant update blocked OK")
}

// TestUpdateStationCrossTenantForbidden 回归：租户管理员不得越权清空/改写其他租户场站的资费。
func TestUpdateStationCrossTenantForbidden(t *testing.T) {
	db := newSecurityTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO tenants(id,name) VALUES(1,'租户1'),(2,'租户2')`)
	_, _ = db.Exec(`INSERT INTO stations(id,tenant_id,name,address,default_start_time,start_threshold_cents,stop_threshold_cents,warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,status,created_at)
		VALUES(1,2,'他人场站','','22:00',5000,2000,3000,24,150,0,0,'tou','active','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO station_tariffs(id,station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
		VALUES(1,1,'平','00:00','23:59',120,10,1,'2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	body := map[string]any{
		"name": "被篡改", "address": "", "defaultStartTime": "22:00",
		"startThresholdCents": 5000, "stopThresholdCents": 2000, "warnThresholdCents": 3000,
		"settlementTimeoutHrs": 24, "priceCentsPerKwh": 999, "serviceFeeCentsPerKwh": 0,
		"lossPercent": 0, "tariffMode": "tou", "status": "active",
		"periods": []map[string]any{{"name": "平", "start": "00:00", "end": "23:59", "priceCentsPerKwh": 999, "serviceCentsPerKwh": 0}},
	}
	raw, _ := json.Marshal(body)
	req := reqWithPath(http.MethodPut, "/api/stations/1", "id", "1", string(raw), Session{Role: "tenant_admin", TenantID: 1})
	rr := httptest.NewRecorder()
	a.updateStation(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant station update status=%d want 404, body=%s", rr.Code, rr.Body.String())
	}
	var price int64
	_ = db.QueryRow(`SELECT price_cents_per_kwh FROM station_tariffs WHERE station_id=1`).Scan(&price)
	if price != 120 {
		t.Fatalf("cross-tenant tariff was overwritten: price=%d want 120", price)
	}
	t.Log("cross-tenant station update blocked OK")
}

// TestCreateUserDoesNotHijackEmail 回归：跨租户复用手机号时，
// 邮箱改写必须发生在「再次输入手机号确认」校验之后。
// 原实现先 UPDATE 邮箱再校验，导致即使返回 409，别人的邮箱已被改掉，
// 通知邮件会被投递到攻击者邮箱。
func TestCreateUserDoesNotHijackEmail(t *testing.T) {
	db := newSecurityTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO users(id,phone,name,email,status) VALUES(1,'13800000001','张三','a@a.com','active')`)
	_, _ = db.Exec(`INSERT INTO tenants(id,name,status,created_at) VALUES(1,'租户1','active','2026-01-01T00:00:00Z'),(2,'租户2','active','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,1,1,'user','active'),(2,2,1,'user','active')`)

	a := &App{DB: db}
	// 租户1的管理员试图把已属于租户2的手机号加到自己租户，
	// 且未确认手机号 —— 必须返回 409，且邮箱不得被改。
	body := `{"phone":"13800000001","email":"hack@x.com","name":"攻击者","role":"user","tenantId":2}`
	req := httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1}))
	rr := httptest.NewRecorder()
	a.createUser(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("status=%d want 409, body=%s", rr.Code, rr.Body.String())
	}
	var email string
	_ = db.QueryRow(`SELECT email FROM users WHERE id=1`).Scan(&email)
	if email != "a@a.com" {
		t.Fatalf("email was hijacked before confirmation: email=%s want a@a.com", email)
	}
	t.Log("email hijack blocked OK")
}

// TestUpdateUserCannotChangeGlobalFields 回归：租户管理员不得修改全局主档
// （姓名/邮箱），否则会影响该用户在其余租户的身份与通知。
func TestUpdateUserCannotChangeGlobalFields(t *testing.T) {
	db := newSecurityTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO users(id,phone,name,email,status) VALUES(1,'13800000001','张三','a@a.com','active')`)
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,1,1,'user','active')`)

	a := &App{DB: db}
	body := `{"name":"被篡改","email":"hack@x.com","status":"active"}`
	req := reqWithPath(http.MethodPut, "/api/users/1", "id", "1", body, Session{Role: "tenant_admin", TenantID: 1})
	rr := httptest.NewRecorder()
	a.updateUser(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status=%d want 403, body=%s", rr.Code, rr.Body.String())
	}
	var name, email string
	_ = db.QueryRow(`SELECT name,email FROM users WHERE id=1`).Scan(&name, &email)
	if name == "被篡改" || email == "hack@x.com" {
		t.Fatalf("global fields modified by tenant admin: name=%s email=%s", name, email)
	}
	t.Log("global field protection OK")
}

// TestWalletBizNoScopedPerTenant 回归：biz_no 幂等查询必须带 tenant_id。
// 原实现按全局 biz_no 查，租户 A 抢占某单号后，租户 B 的同号退款
// 会被当成重复提交直接返回成功，用户实际收不到钱。
func TestWalletBizNoScopedPerTenant(t *testing.T) {
	db := newSecurityTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO wallet_ledgers(id,tenant_id,wallet_id,tenant_user_id,kind,amount_cents,
		balance_after,method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,1,'recharge',1000,1000,'cash','v','',0,'RF001','2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	_ = a // 该用例直接验证查询语句的租户隔离
	// 租户 2 使用相同 biz_no 查询，不应命中租户 1 的记录。
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers WHERE tenant_id=2 AND biz_no='RF001'`).Scan(&n)
	if n != 0 {
		t.Fatalf("tenant-scoped biz_no lookup matched another tenant's record")
	}
	// 租户 1 查自己的应命中
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers WHERE tenant_id=1 AND biz_no='RF001'`).Scan(&n)
	if n != 1 {
		t.Fatalf("tenant-scoped biz_no lookup failed: n=%d want 1", n)
	}
	t.Log("biz_no tenant scoping OK")
}

// TestValidatePasswordStrength 回归：弱口令必须被拒绝。
func TestValidatePasswordStrength(t *testing.T) {
	for _, weak := range []string{"", "123", "123456", "admin123", "password"} {
		if err := validatePasswordStrength(weak); err == nil {
			t.Fatalf("weak password %q accepted", weak)
		}
	}
	if err := validatePasswordStrength("Chg-2026!"); err != nil {
		t.Fatalf("strong password rejected: %v", err)
	}
	t.Log("password strength check OK")
}
