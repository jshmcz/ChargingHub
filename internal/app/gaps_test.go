package app

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMyLedgersKindIsString 回归：wallet_ledgers.kind 是 TEXT，
// 早期误把扫描目标写成 int64，导致只要有流水接口就 500。
func TestMyLedgersKindIsString(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	_, err := db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'recharge',1000,11000,'cash','V1','test',0,'recharge:1:V1','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/my/ledgers", nil)
	req = req.WithContext(contextWith(req, Session{Role: "user", UserID: 1, TenantID: 1, TenantUserID: 1}))
	w := httptest.NewRecorder()
	a.myLedgers(w, req)

	if w.Code != 200 {
		t.Fatalf("myLedgers returned %d: %s", w.Code, w.Body.String())
	}
	var env struct {
		Code int `json:"code"`
		Data []struct {
			Kind string `json:"kind"`
		} `json:"data"`
	}
	if err = json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data) != 1 || env.Data[0].Kind != "recharge" {
		t.Fatalf("unexpected ledger rows: %+v", env.Data)
	}
	if hdr := w.Header().Get("X-Total-Count"); hdr != "1" {
		t.Fatalf("X-Total-Count = %q want 1", hdr)
	}
}

// TestRefundCannotDrainChargingOrderReserve 回归：充电中订单即使 preAuth=0、
// energy_final=0（默认场站配置），也已产生实时扣减与待结算账单，
// 此时必须预留待扣金额，不能把余额退到 0。
func TestRefundCannotDrainChargingOrderReserve(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 充电中订单：实时账单 900 分，尚未来得及扣（0 分），场站默认 preAuth=0。
	// 退款若把余额退到 0，结算时 900 分只能透支 —— 必须预留这 900 分。
	_, err := db.Exec(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,start_at,
		energy_wh,amount_cents,pre_auth_cents,energy_final,realtime_paid_cents,live_amount_cents)
		VALUES(1,1,1,1,1,'charging','2026-01-01T00:00:00Z',6000,0,0,0,0,900)`)
	if err != nil {
		t.Fatal(err)
	}

	body := `{"userId":1,"amountCents":10000,"method":"cash","bizNo":"refund-test"}`
	req := httptest.NewRequest("POST", "/api/wallet/refund", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	w := httptest.NewRecorder()
	a.refund(w, req)
	t.Logf("refund response: code=%d body=%s", w.Code, w.Body.String())

	if w.Code == 200 {
		t.Fatalf("refund must be rejected while a charging order has unsettled reserve: %s", w.Body.String())
	}
	var bal int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&bal)
	if bal != 10000 {
		t.Fatalf("balance changed on rejected refund: %d want 10000", bal)
	}
}

// TestFailedStartReleasesFundsAndReservation 回归：桩端拒绝启机（0x33 失败）后
// 订单置 stopped，必须解冻预扣、退回实时已扣款、关闭 active 预约，
// 否则资金与枪会被永久锁死。
func TestFailedStartReleasesFundsAndReservation(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 预扣 1000 分已冻结，实时已扣 900 分，钱包余额 10000-900=9100。
	_, err := db.Exec(`UPDATE wallets SET balance_cents=9100,frozen_cents=1000 WHERE id=1`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,start_at,
		energy_wh,pre_auth_cents,pre_auth_released,realtime_paid_cents,live_amount_cents)
		VALUES(1,1,1,1,1,'stopped','2026-01-01T00:00:00Z',0,1000,0,900,900)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO reservations(id,tenant_id,station_id,gun_id,tenant_user_id,status)
		VALUES(1,1,1,1,1,'active')`)
	if err != nil {
		t.Fatal(err)
	}
	// 实时扣款的原始流水
	_, err = db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'consume',-900,9100,'realtime_charge','','',0,'RT:1:1','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}

	a.reapFailedStartOrders()

	var balance, frozen, paid int64
	_ = db.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE id=1`).Scan(&balance, &frozen)
	_ = db.QueryRow(`SELECT realtime_paid_cents FROM orders WHERE id=1`).Scan(&paid)
	if balance != 10000 || frozen != 0 || paid != 0 {
		t.Fatalf("funds not restored: balance=%d frozen=%d paid=%d", balance, frozen, paid)
	}
	var resStatus string
	_ = db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "cancelled" {
		t.Fatalf("reservation status = %s want cancelled", resStatus)
	}
	// I1：余额 = Σ流水（原始 -900 + 退回 +900 = 0，初始 10000）
	var total int64
	_ = db.QueryRow(`SELECT COALESCE(SUM(amount_cents),0) FROM wallet_ledgers WHERE tenant_id=1`).Scan(&total)
	if 10000+total != balance {
		t.Fatalf("I1 broken: 10000+%d != %d", total, balance)
	}
	// 幂等：再跑一轮不得重复退款
	a.reapFailedStartOrders()
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("second cleanup changed balance: %d", balance)
	}
}
