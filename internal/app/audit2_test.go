package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRechargeCanPartiallyRepayNegativeBalance 回归（f8e317c 引入）：
// 结算允许负余额后，注释声称「欠款由后续充值自动冲抵（余额从负数往上加）」，
// 但 walletMutation 的 `after < 0` 守卫把小额充值一并拒绝，用户必须一次性
// 足额还清才能入账。充值只会让余额增加，不该套用「不能退成负数」的守卫。
func TestRechargeCanPartiallyRepayNegativeBalance(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	// 用户 1 结算后余额 -20000 分（-200 元），钱包必须存在。
	if _, err := db.Exec(`UPDATE wallets SET balance_cents=-20000 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	a := &App{DB: db}

	body := `{"userId":1,"amountCents":5000,"method":"cash","bizNo":"partrepay1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/wallets/recharge", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "admin", TenantID: 1, UserID: 1}))
	w := httptest.NewRecorder()
	a.recharge(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("小额充值冲抵欠款应成功，status=%d body=%s", w.Code, w.Body.String())
	}
	var bal, total int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&bal)
	_ = db.QueryRow(`SELECT COALESCE(SUM(amount_cents),0) FROM wallet_ledgers WHERE tenant_id=1`).Scan(&total)
	// 初始余额 0，欠款 -20000 由结算流水产生；这里只校验充值后 = -20000+5000。
	if bal != -15000 {
		t.Fatalf("充值后余额=%d want -15000（部分还款）", bal)
	}
	// 退款（用户主动退钱）仍不得把余额退成负数——守卫必须保留。
	refundBody := `{"userId":1,"amountCents":1000,"method":"cash","bizNo":"refundneg1"}`
	rreq := httptest.NewRequest(http.MethodPost, "/api/wallets/refund", strings.NewReader(refundBody))
	rreq = rreq.WithContext(contextWith(rreq, Session{Role: "admin", TenantID: 1, UserID: 1}))
	rw := httptest.NewRecorder()
	a.refund(rw, rreq)
	if rw.Code == http.StatusOK {
		t.Fatalf("负余额用户主动退款应被拒，实际 %d", rw.Code)
	}
	_ = total
}

// TestExportReconciliationUserScope 回归：普通用户导出对账 CSV 只能看到自己，
// 早期只按 tenant_id 过滤，越权拿到本租户全部用户的姓名/手机号/余额。
func TestExportReconciliationUserScope(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	// 测试库已预置 users(1)=张三/13800000001、tenant_users(1)、wallets(1)。
	// 再造一个其他用户（tenant_user_id=2）的流水，用于检测越权泄露。
	_, _ = db.Exec(`INSERT OR IGNORE INTO users(id,phone,name) VALUES(2,'13900000002','用户乙')`)
	_, _ = db.Exec(`INSERT OR IGNORE INTO tenant_users(id,tenant_id,user_id,role) VALUES(2,1,2,'user')`)
	for _, u := range []struct {
		tuID   int64
		amount int64
		biz    string
	}{
		{1, 10000, "RC-U1"},
		{2, 20000, "RC-U2"},
	} {
		_, _ = db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
			biz_no,created_at) VALUES(1,?,?,'recharge',?,?,'`+u.biz+`','2026-12-09T10:00:00Z')`, u.tuID, u.tuID, u.amount, u.amount)
	}
	a := &App{DB: db}

	// 以用户甲（tenant_user_id=1）身份导出对账。
	req := httptest.NewRequest(http.MethodGet, "/api/reports/reconciliation/export", nil)
	req = req.WithContext(contextWith(req, Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}))
	w := httptest.NewRecorder()
	a.exportReconciliation(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("导出对账 status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "13900000002") || strings.Contains(body, "用户乙") {
		t.Fatalf("普通用户导出越权看到其他用户数据：%s", body)
	}
	if !strings.Contains(body, "13800000001") {
		t.Fatalf("普通用户应看到自己的数据：%s", body)
	}
	_ = json.Valid([]byte(body))
}

// TestFailedStartZeroPreAuthDoesNotLoop 回归：默认场站 preAuth=0、启机失败
// 发生在首轮实时扣费之前（paid=0）时，stopped 订单必须一次性收口并打标记，
// 否则 reapFailedStartOrders 每 10 秒重复扫出同一笔，制造无效事务+日志刷屏，
// 累积超过 LIMIT 200 后真正需要退款的订单会被饿死。
func TestFailedStartZeroPreAuthDoesNotLoop(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// preAuth=0、paid=0 的 stopped 订单 + 一笔 active 预约。
	_, err := db.Exec(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,start_at,
		pre_auth_cents,pre_auth_released,realtime_paid_cents,live_amount_cents)
		VALUES(1,1,1,1,1,'stopped','2026-01-01T00:00:00Z',0,0,0,0)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO reservations(id,tenant_id,station_id,gun_id,tenant_user_id,status)
		VALUES(1,1,1,1,1,'active')`)
	if err != nil {
		t.Fatal(err)
	}

	a.reapFailedStartOrders()

	// 预约必须被关闭，且订单必须打上收口标记，避免下一轮再次命中。
	var resStatus string
	_ = db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "cancelled" {
		t.Fatalf("预约状态=%s want cancelled", resStatus)
	}
	var released int
	_ = db.QueryRow(`SELECT pre_auth_released FROM orders WHERE id=1`).Scan(&released)
	if released != 1 {
		t.Fatalf("stopped 订单未打收口标记（pre_auth_released=%d），下一轮会重复扫出", released)
	}
	// 第二轮不得再产生任何变更（用日志无法断言，改为确认幂等状态不回退）。
	a.reapFailedStartOrders()
	_ = db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "cancelled" {
		t.Fatalf("第二轮后预约状态回退=%s", resStatus)
	}
}
