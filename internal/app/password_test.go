package app

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	_ "modernc.org/sqlite"
)

// newPasswordTestDB 建一个带 password_hash 与 sessions 的最小库。
func newPasswordTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, ddl := range []string{
		`CREATE TABLE users(id INTEGER PRIMARY KEY, phone TEXT, email TEXT, name TEXT, role TEXT, status TEXT, password_hash TEXT, created_at TEXT)`,
		`CREATE TABLE tenant_users(id INTEGER PRIMARY KEY, tenant_id INTEGER, user_id INTEGER, role TEXT, status TEXT)`,
		`CREATE TABLE sessions(token TEXT PRIMARY KEY, user_id INTEGER, tenant_id INTEGER, tenant_user_id INTEGER, role TEXT, device_id TEXT, ip TEXT, ua TEXT, expires_at TEXT, last_active TEXT)`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func seedUser(t *testing.T, db *sql.DB, id int64, phone, role string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte("oldpass123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO users(id,phone,name,role,status,password_hash,created_at)
		VALUES(?,?,?,?,'active',?,?)`, id, phone, "用户"+phone, role, string(hash), "2026-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
}

func hashOf(t *testing.T, db *sql.DB, userID int64) string {
	t.Helper()
	var h string
	if err := db.QueryRow(`SELECT password_hash FROM users WHERE id=?`, userID).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

// TestResetPasswordByTenantAdmin 回归：租户管理员应能重置本租户用户的口令。
//
// 需求：租户可对「所对应的用户」重置密码。
func TestResetPasswordByTenantAdmin(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 10, "13800000010", "user")
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,7,10,'user','active')`)

	a := &App{DB: db}
	s := Session{UserID: 99, TenantID: 7, Role: "tenant_admin"}
	req := reqWithPath(http.MethodPost, "/api/users/10/password", "id", "10",
		`{"newPassword":"newpass456"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 新口令必须生效
	if bcrypt.CompareHashAndPassword([]byte(hashOf(t, db, 10)), []byte("newpass456")) != nil {
		t.Fatalf("new password should be effective")
	}
}

// TestResetPasswordCrossTenantForbidden 回归：租户管理员不得重置跨租户用户的口令。
//
// 口令哈希在全局主档 users 表里，而用户与租户是多对多关系。
// 若租户 A 的管理员能重置一个「同时属于租户 B」的用户口令，
// 就等于拿到了该用户在租户 B 的登录凭证，绕过租户隔离。
func TestResetPasswordCrossTenantForbidden(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 10, "13800000010", "user")
	// 同一用户同时属于租户 7 与租户 8
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES
		(1,7,10,'user','active'),(2,8,10,'user','active')`)

	a := &App{DB: db}
	s := Session{UserID: 99, TenantID: 7, Role: "tenant_admin"}
	req := reqWithPath(http.MethodPost, "/api/users/10/password", "id", "10",
		`{"newPassword":"newpass456"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant reset should be forbidden, got status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 原口令必须保持不变
	if bcrypt.CompareHashAndPassword([]byte(hashOf(t, db, 10)), []byte("oldpass123")) != nil {
		t.Fatalf("password must not change on forbidden path")
	}
}

// TestResetPasswordSuperForbiddenForTenant 回归：租户管理员不得重置超管口令。
//
// 即便超管账号被误挂进 tenant_users，租户管理员也不能重置其口令，
// 否则等同于接管平台。
func TestResetPasswordSuperForbiddenForTenant(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 1, "13900000001", "super")
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,7,1,'user','active')`)

	a := &App{DB: db}
	s := Session{UserID: 99, TenantID: 7, Role: "tenant_admin"}
	req := reqWithPath(http.MethodPost, "/api/users/1/password", "id", "1",
		`{"newPassword":"newpass456"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("resetting super password should be forbidden, got status=%d body=%s", rec.Code, rec.Body.String())
	}
	if bcrypt.CompareHashAndPassword([]byte(hashOf(t, db, 1)), []byte("oldpass123")) != nil {
		t.Fatalf("super password must not change")
	}
}

// TestResetPasswordUnrelatedUserForbidden 回归：租户管理员不得重置与自己租户无关的用户。
func TestResetPasswordUnrelatedUserForbidden(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 20, "13800000020", "user")
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,9,20,'user','active')`)

	a := &App{DB: db}
	s := Session{UserID: 99, TenantID: 7, Role: "tenant_admin"}
	req := reqWithPath(http.MethodPost, "/api/users/20/password", "id", "20",
		`{"newPassword":"newpass456"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("unrelated user reset should be 404, got status=%d body=%s", rec.Code, rec.Body.String())
	}
}

// TestResetPasswordBySuper 回归：超管可重置任意用户口令（含跨租户用户）。
func TestResetPasswordBySuper(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 10, "13800000010", "user")
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES
		(1,7,10,'user','active'),(2,8,10,'user','active')`)

	a := &App{DB: db}
	s := Session{UserID: 1, TenantID: 0, Role: "super"}
	req := reqWithPath(http.MethodPost, "/api/users/10/password", "id", "10",
		`{"newPassword":"newpass456"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("super should be able to reset, got status=%d body=%s", rec.Code, rec.Body.String())
	}
	if bcrypt.CompareHashAndPassword([]byte(hashOf(t, db, 10)), []byte("newpass456")) != nil {
		t.Fatalf("new password should be effective")
	}
}

// TestResetPasswordKicksOnlyOwnTenantSessions 回归：租户管理员重置口令只踢本租户会话。
func TestResetPasswordKicksOnlyOwnTenantSessions(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 10, "13800000010", "user")
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,7,10,'user','active')`)
	_, _ = db.Exec(`INSERT INTO sessions(token,user_id,tenant_id,role,expires_at,last_active) VALUES
		('tok-t7',10,7,'user','2099-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	// 另一个租户的会话（历史残留）
	_, _ = db.Exec(`INSERT INTO sessions(token,user_id,tenant_id,role,expires_at,last_active) VALUES
		('tok-t8',10,8,'user','2099-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	s := Session{UserID: 99, TenantID: 7, Role: "tenant_admin"}
	req := reqWithPath(http.MethodPost, "/api/users/10/password", "id", "10",
		`{"newPassword":"newpass456"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token='tok-t7'`).Scan(&n)
	if n != 0 {
		t.Fatalf("own-tenant session should be kicked")
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE token='tok-t8'`).Scan(&n)
	if n != 1 {
		t.Fatalf("other-tenant session must be preserved")
	}
}

// TestResetPasswordRejectsWeakPassword 回归：重置走同一套强度校验。
func TestResetPasswordRejectsWeakPassword(t *testing.T) {
	db := newPasswordTestDB(t)
	defer db.Close()
	seedUser(t, db, 10, "13800000010", "user")
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,7,10,'user','active')`)

	a := &App{DB: db}
	s := Session{UserID: 99, TenantID: 7, Role: "tenant_admin"}
	req := reqWithPath(http.MethodPost, "/api/users/10/password", "id", "10",
		`{"newPassword":"123"}`, s)
	rec := httptest.NewRecorder()
	a.resetPassword(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("weak password should be rejected, got status=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "长度") {
		t.Fatalf("unexpected error message: %s", rec.Body.String())
	}
}
