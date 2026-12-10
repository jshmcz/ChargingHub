package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestRefundOrderConcurrentOverRefund 回归：订单退单的「累计退款不超过实收金额」
// 校验必须在加锁/事务内重新读取累计值。
//
// 漏洞成因（本轮审计发现）：
//   - refundOrder 在 a.mu.Lock() **之前**用 a.DB.QueryRow 读取 refunded，并判断
//     `refunded + amount > paid`；
//   - 退单单号是 OR:<订单号>:<random>，每次请求都不同，幂等检查挡不住第二笔；
//   - 两个并发请求都可能在任一笔写入前读到 refunded=0，双双通过校验，
//     各自写入一笔正数退款流水 —— 累计退款超过订单实收，平台多退真金白银。
//
// 测试手法：主线程先占住 a.mu，让两个退单请求都跑完锁外的额度校验（都读到 0），
// 再一起阻塞在锁上；解锁后两笔依次写入。修复前累计退款 = 1200 > 可退 1000；
// 修复后第二笔在事务内读到已退 600 而被拒，累计 <= 1000。
func TestRefundOrderConcurrentOverRefund(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 订单实收 1000 分（可退上限），钱包余额充足。
	seedOrder(t, db, 1, 1, 1, 1, 1, 1000, "settled")
	if _, err := db.Exec(`UPDATE orders SET amount_cents=1000 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE wallets SET balance_cents=100000 WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	sess := Session{Role: "tenant_admin", TenantID: 1, UserID: 1}
	refund := func(bizNo string) int {
		body := `{"amountCents":600,"remark":"并发退单","bizNo":"` + bizNo + `"}`
		req := httptest.NewRequest(http.MethodPost, "/api/orders/1/refund", strings.NewReader(body))
		req.SetPathValue("id", "1")
		req = req.WithContext(contextWith(req, sess))
		w := httptest.NewRecorder()
		a.refundOrder(w, req)
		t.Logf("refund %s -> code=%d body=%s", bizNo, w.Code, strings.TrimSpace(w.Body.String()))
		return w.Code
	}

	// 占住锁，让两个请求都先完成锁外的额度读取（refunded=0），再一起排队等锁。
	a.mu.Lock()
	done := make(chan int, 2)
	go func() { done <- refund("concur1") }()
	time.Sleep(100 * time.Millisecond) // 确保 G1 已读额度并阻塞在锁上
	go func() { done <- refund("concur2") }()
	time.Sleep(100 * time.Millisecond) // 确保 G2 已读额度并阻塞在锁上
	a.mu.Unlock()
	c1, c2 := <-done, <-done

	var total int64
	_ = db.QueryRow(`SELECT COALESCE(SUM(amount_cents),0) FROM wallet_ledgers
		WHERE tenant_id=1 AND kind='refund' AND biz_no LIKE 'OR:1:%'`).Scan(&total)
	if total > 1000 {
		t.Fatalf("并发退单突破累计上限：两笔状态=%d/%d，累计退款 %d 分 > 订单实收 1000 分（资金漏洞）", c1, c2, total)
	}
	t.Logf("并发退单被正确约束：两笔状态=%d/%d，累计退款 %d 分", c1, c2, total)
}
