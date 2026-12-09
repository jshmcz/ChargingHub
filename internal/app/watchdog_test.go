package app

import (
	"database/sql"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jshmcz/ChargingHub/internal/config"
)

// newWatchdogTestDB 建一个带桩/枪/预约的库。
func newWatchdogTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db := newFundsTestDB(t)
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,notify_enabled,last_seen_at,created_at)
		VALUES(1,1,1,'32068400000001','online',1,1,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at)
		VALUES(1,1,1,1,'G1','T1','charging','2026-01-01T00:00:00Z')`)
	return db
}

// TestReapStaleChargingOrders 回归：长时间无数据上报的 charging 订单必须被收口。
//
// 否则这单永远不会离开 charging：结算超时流程只处理 pending_settle，
// 这把枪被 gunBusy 永久判为占用，再也预约不了、也启动不了。
func TestReapStaleChargingOrders(t *testing.T) {
	db := newWatchdogTestDB(t)
	defer db.Close()
	// 订单 1 小时前下单，之后再无上报
	old := clock.Format2(clock.Now().Add(-time.Hour))
	seedOrder(t, db, 41, 1, 1, 1, 1, 5000, "charging")
	_, _ = db.Exec(`UPDATE orders SET start_at=?,last_report_at='' WHERE id=41`, old)
	// 另一个订单 1 分钟前还在上报 → 不得被收口
	seedOrder(t, db, 42, 1, 1, 1, 1, 5000, "charging")
	_, _ = db.Exec(`UPDATE orders SET start_at=?,last_report_at=? WHERE id=42`,
		old, clock.NowString())

	a := &App{DB: db, Cfg: config.Config{ChargeStaleMinutes: 30}}
	a.reapStaleChargingOrders()

	var status string
	_ = db.QueryRow(`SELECT status FROM orders WHERE id=41`).Scan(&status)
	if status != "settled" {
		t.Fatalf("stale order status=%q want settled (reaped + settled by watchdog)", status)
	}
	// 预扣必须被冲销，用户的可用余额要回来
	var frozen int64
	_ = db.QueryRow(`SELECT frozen_cents FROM wallets WHERE id=1`).Scan(&frozen)
	if frozen != 0 {
		t.Fatalf("frozen_cents=%d want 0 after watchdog settle", frozen)
	}
	// 枪必须被释放
	var gunStatus string
	_ = db.QueryRow(`SELECT status FROM guns WHERE id=1`).Scan(&gunStatus)
	if gunStatus != "idle" {
		t.Fatalf("gun status=%q want idle after reaping stale order", gunStatus)
	}
	// 活跃的订单不能被误收口
	_ = db.QueryRow(`SELECT status FROM orders WHERE id=42`).Scan(&status)
	if status != "charging" {
		t.Fatalf("active order status=%q must stay charging", status)
	}
	t.Log("stale charging order reaped OK")
}

// TestReapStaleChargingOrdersRespectsFreshReport 回归：
// 订单虽然下单很久，但一直在上报 0x13 → 不得收口。
func TestReapStaleChargingOrdersRespectsFreshReport(t *testing.T) {
	db := newWatchdogTestDB(t)
	defer db.Close()
	old := clock.Format2(clock.Now().Add(-10 * time.Hour))
	seedOrder(t, db, 43, 1, 1, 1, 1, 5000, "charging")
	_, _ = db.Exec(`UPDATE orders SET start_at=?,last_report_at=? WHERE id=43`, old, clock.NowString())

	a := &App{DB: db, Cfg: config.Config{ChargeStaleMinutes: 30}}
	a.reapStaleChargingOrders()

	var status string
	_ = db.QueryRow(`SELECT status FROM orders WHERE id=43`).Scan(&status)
	if status != "charging" {
		t.Fatalf("order with fresh telemetry must stay charging, got %q", status)
	}
	t.Log("fresh report protects active order OK")
}

// TestStopChargeReleasesGunAndReservation 回归：手动停止充电必须同时收口枪与预约单。
func TestStopChargeReleasesGunAndReservation(t *testing.T) {
	db := newWatchdogTestDB(t)
	defer db.Close()
	seedOrder(t, db, 44, 1, 1, 1, 1, 5000, "charging")
	_, _ = db.Exec(`INSERT INTO reservations(id,tenant_id,station_id,gun_id,tenant_user_id,start_at,status,created_at)
		VALUES(1,1,1,1,1,'2026-01-01T00:00:00Z','active','2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	body := `{"gunId":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/charge/stop", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.stopCharge(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("stopCharge status=%d body=%s", rr.Code, rr.Body.String())
	}
	var gunStatus string
	_ = db.QueryRow(`SELECT status FROM guns WHERE id=1`).Scan(&gunStatus)
	if gunStatus != "idle" {
		t.Fatalf("gun status=%q want idle", gunStatus)
	}
	var resStatus string
	_ = db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "completed" {
		t.Fatalf("reservation status=%q want completed", resStatus)
	}
	t.Log("stop releases gun and reservation OK")
}

// TestDisabledPileRejectsStartAndReserve 回归：运营停用的桩不得被启动或预约。
func TestDisabledPileRejectsStartAndReserve(t *testing.T) {
	db := newWatchdogTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`UPDATE piles SET enabled=0 WHERE id=1`)
	a := &App{DB: db}

	// 启动
	body := `{"gunId":1,"userId":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/charge/start", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.startCharge(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("start on disabled pile status=%d want 409, body=%s", rr.Code, rr.Body.String())
	}
	// 预约
	body2 := `{"stationId":1,"gunId":1,"userId":1}`
	req2 := httptest.NewRequest(http.MethodPost, "/api/charge/reserve", strings.NewReader(body2))
	req2 = req2.WithContext(contextWith(req2, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr2 := httptest.NewRecorder()
	a.createReservation(rr2, req2)
	if rr2.Code != http.StatusConflict {
		t.Fatalf("reserve on disabled pile status=%d want 409, body=%s", rr2.Code, rr2.Body.String())
	}
	// 不得产生任何订单或预约
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&n)
	if n != 0 {
		t.Fatalf("order created on disabled pile: n=%d", n)
	}
	_ = db.QueryRow(`SELECT COUNT(*) FROM reservations`).Scan(&n)
	if n != 0 {
		t.Fatalf("reservation created on disabled pile: n=%d", n)
	}
	t.Log("disabled pile rejects start and reserve OK")
}

// TestStartChargeRejectsOfflinePile 回归：离线桩不得启动充电。
//
// 0x34 启机指令会先落库等桩上线后补发。桩若几小时后才恢复联网，
// 就会在用户早已离开的车位上凭空开充并扣费。
func TestStartChargeRejectsOfflinePile(t *testing.T) {
	db := newWatchdogTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`UPDATE piles SET status='offline' WHERE id=1`)
	a := &App{DB: db}

	body := `{"gunId":1,"userId":1}`
	req := httptest.NewRequest(http.MethodPost, "/api/charge/start", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.startCharge(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("start on offline pile status=%d want 409, body=%s", rr.Code, rr.Body.String())
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&n)
	if n != 0 {
		t.Fatalf("order created on offline pile: n=%d", n)
	}
	// 预扣也不能发生
	var frozen int64
	_ = db.QueryRow(`SELECT frozen_cents FROM wallets WHERE id=1`).Scan(&frozen)
	if frozen != 0 {
		t.Fatalf("frozen_cents=%d want 0 (must not pre-auth on offline pile)", frozen)
	}
	t.Log("offline pile rejects start OK")
}
