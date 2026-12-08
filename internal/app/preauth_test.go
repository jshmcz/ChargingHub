package app

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newPreAuthTestDB 建一个带桩/枪的库，便于直接调用 startCharge。
func newPreAuthTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := newFundsTestDB(t)
	// 桩 + 枪
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,notify_enabled,last_seen_at,created_at)
		VALUES(1,1,1,'32068400000001','online',1,1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at)
		VALUES(1,1,1,1,'G1','T1','idle','2026-01-01T00:00:00Z'),(2,1,1,2,'G2','T2','idle','2026-01-01T00:00:00Z')`)
	return db
}

// TestStartChargeFreezesPreAuth 回归：启动充电时按场站配置预扣（冻结）金额，
// 可用余额随之下降，订单上记录本单预扣额。
func TestStartChargeFreezesPreAuth(t *testing.T) {
	db := newPreAuthTestDB(t)
	defer db.Close()
	// 场站：启动门槛 50 元，预扣 30 元
	_, _ = db.Exec(`UPDATE stations SET start_threshold_cents=5000, pre_auth_cents=3000 WHERE id=1`)
	a := &App{DB: db}

	body := `{"gunId":1,"userId":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/charge/start", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.startCharge(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("startCharge status=%d body=%s", rr.Code, rr.Body.String())
	}

	var balance, frozen int64
	_ = db.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE id=1`).Scan(&balance, &frozen)
	if frozen != 3000 {
		t.Fatalf("frozen_cents=%d want 3000", frozen)
	}
	if balance != 10000 {
		t.Fatalf("balance changed on freeze: %d want 10000", balance)
	}
	// 订单必须记下预扣额
	var preAuth int64
	_ = db.QueryRow(`SELECT pre_auth_cents FROM orders ORDER BY id DESC LIMIT 1`).Scan(&preAuth)
	if preAuth != 3000 {
		t.Fatalf("order pre_auth_cents=%d want 3000", preAuth)
	}
	t.Log("pre-auth frozen on start OK")
}

// TestStartChargeRejectsInsufficientAvailable 回归：可用余额不足时必须拒绝启动。
// 账面余额够、但已被别的订单预扣走 → 可用余额不足 → 拒绝。
func TestStartChargeRejectsInsufficientAvailable(t *testing.T) {
	db := newPreAuthTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`UPDATE stations SET start_threshold_cents=5000, pre_auth_cents=3000 WHERE id=1`)
	// 已被冻结 8000 分，账面 10000 → 可用 2000 < 5000
	_, _ = db.Exec(`UPDATE wallets SET frozen_cents=8000 WHERE id=1`)
	a := &App{DB: db}

	body := `{"gunId":1,"userId":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/charge/start", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.startCharge(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("startCharge must fail on insufficient available balance, status=%d body=%s", rr.Code, rr.Body.String())
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&n)
	if n != 0 {
		t.Fatalf("order created despite insufficient balance: n=%d", n)
	}
	t.Log("insufficient available balance rejected OK")
}

// TestPreAuthCannotPromiseSameBalanceTwice 回归：同一份余额不能被两个订单重复预扣。
//
// 余额 10000，启动门槛 0，预扣 8000 → 第一单成功后可用余额只剩 2000，
// 第二单必须因可用余额不足而失败。
func TestPreAuthCannotPromiseSameBalanceTwice(t *testing.T) {
	db := newPreAuthTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`UPDATE stations SET start_threshold_cents=0, pre_auth_cents=8000 WHERE id=1`)
	a := &App{DB: db}

	// 第一单
	body := `{"gunId":1,"userId":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/charge/start", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.startCharge(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("first start status=%d body=%s", rr.Code, rr.Body.String())
	}

	// 第二单（另一把枪）
	body2 := `{"gunId":2,"userId":1}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/charge/start", strings.NewReader(body2))
	req2 = req2.WithContext(contextWith(req2, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr2 := httptest.NewRecorder()
	a.startCharge(rr2, req2)
	if rr2.Code != http.StatusConflict {
		t.Fatalf("second start must fail (balance already promised), status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	var frozen int64
	_ = db.QueryRow(`SELECT frozen_cents FROM wallets WHERE id=1`).Scan(&frozen)
	if frozen != 8000 {
		t.Fatalf("frozen_cents=%d want 8000 (must not double-promised)", frozen)
	}
	t.Log("no double promise of same balance OK")
}

// TestSettleReleasesPreAuth 回归：结算时冲销预扣并按实际消费扣款，
// 冻结额归零，余额只被扣实际消费金额。
func TestSettleReleasesPreAuth(t *testing.T) {
	db := newPreAuthTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 预扣 3000，订单实际消费 100 分（1000 Wh = 1 度 × 100 分/度）
	_, _ = db.Exec(`UPDATE wallets SET frozen_cents=3000 WHERE id=1`)
	seedOrder(t, db, 21, 1, 1, 1, 1, 1000, "charging")
	_, _ = db.Exec(`UPDATE orders SET pre_auth_cents=3000 WHERE id=21`)

	if err := a.settleOrder(21); err != nil {
		t.Fatalf("settleOrder failed: %v", err)
	}
	var balance, frozen int64
	_ = db.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE id=1`).Scan(&balance, &frozen)
	if frozen != 0 {
		t.Fatalf("frozen_cents=%d want 0 after settle", frozen)
	}
	if balance != 9900 {
		t.Fatalf("balance=%d want 9900 (10000-100 actual charge)", balance)
	}
	var released int
	_ = db.QueryRow(`SELECT pre_auth_released FROM orders WHERE id=21`).Scan(&released)
	if released != 1 {
		t.Fatalf("pre_auth_released=%d want 1", released)
	}
	t.Log("pre-auth released on settle OK")
}

// TestSettleIsIdempotentOnPreAuth 回归：重复结算不得把冻结额减成负数。
func TestSettleIsIdempotentOnPreAuth(t *testing.T) {
	db := newPreAuthTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	_, _ = db.Exec(`UPDATE wallets SET frozen_cents=3000 WHERE id=1`)
	seedOrder(t, db, 22, 1, 1, 1, 1, 1000, "charging")
	_, _ = db.Exec(`UPDATE orders SET pre_auth_cents=3000 WHERE id=22`)

	if err := a.settleOrder(22); err != nil {
		t.Fatalf("first settle failed: %v", err)
	}
	// 幂等重放：订单已 settled，settleOrder 直接返回
	if err := a.settleOrder(22); err != nil {
		t.Fatalf("second settle failed: %v", err)
	}
	var frozen, balance int64
	_ = db.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE id=1`).Scan(&balance, &frozen)
	if frozen != 0 {
		t.Fatalf("frozen_cents=%d want 0 after repeated settle", frozen)
	}
	if balance != 9900 {
		t.Fatalf("balance=%d want 9900 (must not charge twice)", balance)
	}
	t.Log("pre-auth settle idempotent OK")
}

// TestRefundBlockedWhileFrozen 回归：有钱被预扣冻结时不得退款。
func TestRefundBlockedWhileFrozen(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`UPDATE wallets SET frozen_cents=3000 WHERE id=1`)
	a := &App{DB: db}

	body := `{"userId":1,"amountCents":1000,"method":"cash","bizNo":"RF-FROZEN-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/refund", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.refund(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("refund while frozen status=%d want 409, body=%s", rr.Code, rr.Body.String())
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers`).Scan(&n)
	if n != 0 {
		t.Fatalf("refund while frozen created %d ledgers", n)
	}
	t.Log("refund blocked while frozen OK")
}

// TestStopThresholdUsesAvailableBalance 回归：断电判定必须看可用余额，
// 不能只看账面余额（否则同一笔钱能被多个订单重复承诺）。
func TestStopThresholdUsesAvailableBalance(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	// 断电阈值 20 元；账面 10000 但冻结 9000 → 可用 1000 < 2000 → 必须断电
	_, _ = db.Exec(`UPDATE stations SET stop_threshold_cents=2000, warn_threshold_cents=3000 WHERE id=1`)
	_, _ = db.Exec(`UPDATE wallets SET frozen_cents=9000 WHERE id=1`)
	seedOrder(t, db, 31, 1, 1, 1, 1, 1000, "charging")
	// 需要一把枪和桩才能发停止指令
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,notify_enabled,last_seen_at,created_at)
		VALUES(1,1,1,'32068400000001','online',1,1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at)
		VALUES(1,1,1,1,'G1','T1','charging','2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	a.schedulerTick()

	var status string
	_ = db.QueryRow(`SELECT status FROM orders WHERE id=31`).Scan(&status)
	if status == "charging" {
		t.Fatalf("order must be auto-stopped when available balance < stop threshold")
	}
	t.Log("stop threshold uses available balance OK")
}
