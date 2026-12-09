package app

import (
	"net/http"
	"testing"
	"time"

	"github.com/jshmcz/ChargingHub/internal/clock"
)

// 充电实时扣费的场景测试。
//
// 覆盖的是这次改造真正要解决的问题：
//   1. 充电中钱包余额随电量实时下降（用户端能看到「已经花了多少」）；
//   2. 余额被实时扣减后，「低于断电阈值自动断电」真正生效；
//   3. 多单并发时余额不会被扣成负数（防超支）；
//   4. **最终账单金额与改造前完全一致**（免单/起步/封顶口径不变）——
//      这是最关键的一条：实时扣减只改变「什么时候扣」，不改变「扣多少」；
//   5. 结算幂等、账实一致不变量全程成立。

// reportEnergy 模拟桩端 0x13 遥测上报：刷新订单电量并落一条电量快照。
func (e *scenarioEnv) reportEnergy(orderID int64, cumWh int64, at time.Time) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE orders SET energy_wh=?, last_report_at=? WHERE id=?`,
		cumWh, clock.Format2(at), orderID); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(?,?,?)`,
		orderID, clock.Format2(at), cumWh); err != nil {
		e.t.Fatal(err)
	}
}

// orderRealtime 读取订单的实时扣减字段（已扣金额、实时预估金额）。
func (e *scenarioEnv) orderRealtime(id int64) (paid, live int64) {
	e.t.Helper()
	if err := e.db.QueryRow(`SELECT realtime_paid_cents,live_amount_cents FROM orders WHERE id=?`, id).
		Scan(&paid, &live); err != nil {
		e.t.Fatalf("read realtime: %v", err)
	}
	return
}

// realtimeLedgerRows 统计某订单的实时扣费流水：笔数与金额合计。
func (e *scenarioEnv) realtimeLedgerRows(orderID int64) (int, int64) {
	e.t.Helper()
	var n int
	var sum int64
	if err := e.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(amount_cents),0) FROM wallet_ledgers
		WHERE tenant_id=1 AND biz_no LIKE 'RT:'||?||':%'`, orderID).Scan(&n, &sum); err != nil {
		e.t.Fatalf("sum realtime ledgers: %v", err)
	}
	return n, sum
}

// setOrderWindow 覆盖订单的开始/结束时间，用来构造确定的计费时长。
func (e *scenarioEnv) setOrderWindow(id int64, start, end time.Time) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE orders SET start_at=?,end_at=? WHERE id=?`,
		clock.Format2(start), clock.Format2(end), id); err != nil {
		e.t.Fatal(err)
	}
}

// orderAmount 读取订单的最终账单金额。
func (e *scenarioEnv) orderAmount(id int64) int64 {
	e.t.Helper()
	var v int64
	if err := e.db.QueryRow(`SELECT amount_cents FROM orders WHERE id=?`, id).Scan(&v); err != nil {
		e.t.Fatalf("read amount: %v", err)
	}
	return v
}

// TestRealtimeChargeDeductsWalletWhileCharging 充电中钱包余额随电量实时下降。
func TestRealtimeChargeDeductsWalletWhileCharging(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 桩端上报 5 度电：电费 5×100 + 服务费 5×20 = 600 分。
	e.reportEnergy(orderID, 5000, clock.Now())

	e.app.realtimeChargePass()

	w := e.wallet()
	if w.Balance != 10000-600 {
		t.Fatalf("余额未随电量实时扣减：got %d 分，want %d 分", w.Balance, 10000-600)
	}
	paid, live := e.orderRealtime(orderID)
	if paid != 600 || live != 600 {
		t.Fatalf("realtime_paid=%d live=%d，want 600/600", paid, live)
	}
	n, sum := e.realtimeLedgerRows(orderID)
	if n != 1 || sum != -600 {
		t.Fatalf("实时流水 %d 笔合计 %d 分，want 1 笔 / -600 分", n, sum)
	}
	// 账实一致：余额减少多少，流水就少多少。
	e.assertAllInvariants("实时扣费后")
}

// TestRealtimeChargeNotDeductBelowThreshold 未到 1 元不产生流水，避免账单被刷屏。
func TestRealtimeChargeNotDeductBelowThreshold(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 只充 0.2 度电 = 24 分 < 100 分阈值：不入账，但实时金额照常更新。
	e.reportEnergy(orderID, 200, clock.Now())
	e.app.realtimeChargePass()

	w := e.wallet()
	if w.Balance != 10000 {
		t.Fatalf("未达阈值却扣了钱：余额 %d 分", w.Balance)
	}
	if n, _ := e.realtimeLedgerRows(orderID); n != 0 {
		t.Fatalf("未达阈值却写了 %d 条实时流水", n)
	}
	_, live := e.orderRealtime(orderID)
	if live != 24 {
		t.Fatalf("实时预估金额 %d 分，want 24", live)
	}
	e.assertAllInvariants("未达阈值")
}

// TestRealtimeChargeStopThresholdTakesEffect 余额被实时扣减后断电阈值真正生效。
//
// 改造前：充电中账面余额不变 → 可用余额恒定 → 「低于断电阈值自动断电」永不触发。
// 改造后：余额随电量下降 → 跌破阈值即断电。
func TestRealtimeChargeStopThresholdTakesEffect(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 余额 3000 分：启动门槛 1000 + 预扣 2000 = 3000，刚好够启动。
	e.seedBalance(3000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 充 5 度电 = 600 分：余额 3000→2400，可用余额 2400-2000=400 < 断电阈值 500。
	e.reportEnergy(orderID, 5000, clock.Now())
	e.app.schedulerTick()

	if got := e.orderStatus(orderID); got != "pending_settle" {
		t.Fatalf("余额跌破断电阈值后订单未自动停止，status=%s", got)
	}
	if got := e.gunStatus(e.gunID); got != "idle" {
		t.Fatalf("断电后充电枪未释放，status=%s", got)
	}
	e.assertAllInvariants("自动断电后")
}

// TestRealtimeChargeMultiOrderNeverOverspends 多单并发时余额不会被扣成负数。
func TestRealtimeChargeMultiOrderNeverOverspends(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 关掉预扣与启动门槛，让用户能同时开两单 —— 这正是超支场景的入口。
	if _, err := e.db.Exec(`UPDATE stations SET pre_auth_cents=0,start_threshold_cents=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	e.seedBalance(3000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge #1 status=%d", code)
	}
	orderA := e.lastOrderID()
	code, _ = e.startCharge(e.gunID2)
	if code != http.StatusOK {
		t.Fatalf("start charge #2 status=%d", code)
	}
	orderB := e.lastOrderID()

	// 两单各充 20 度电 = 2400 分，合计 4800 分 > 余额 3000 分。
	e.reportEnergy(orderA, 20000, clock.Now())
	e.reportEnergy(orderB, 20000, clock.Now())
	e.app.realtimeChargePass()

	w := e.wallet()
	if w.Balance < 0 {
		t.Fatalf("充电过程中余额被扣成负数：%d 分", w.Balance)
	}
	if w.Balance != 0 {
		t.Fatalf("余额应被扣到 0 为止，实际 %d 分", w.Balance)
	}
	// 两单合计扣掉的钱 == 原余额，一分不多。
	paidA, _ := e.orderRealtime(orderA)
	paidB, _ := e.orderRealtime(orderB)
	if paidA+paidB != 3000 {
		t.Fatalf("两单实时扣款合计 %d 分，want 3000", paidA+paidB)
	}
	e.assertAllInvariants("多单并发实时扣费后")
}

// TestRealtimeChargeFinalAmountUnchanged 有/无实时扣减的最终账单金额完全一致。
//
// 这是本次改造最关键的回归防线：实时扣减只改变「什么时候扣钱」，
// 绝不能改变「扣多少钱」—— 免单/起步/封顶三项规则的既有口径必须原样保留。
func TestRealtimeChargeFinalAmountUnchanged(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 免单 30 分钟、起步价 300 分、封顶价 2000 分。
	if _, err := e.db.Exec(`UPDATE stations SET free_minutes=30,min_fee_cents=300,max_fee_cents=2000 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	e.seedBalance(20000)

	start := clock.Now().Add(-2 * time.Hour)
	end := clock.Now()

	// ── 订单 A：走实时扣减 ──
	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge A status=%d", code)
	}
	orderA := e.lastOrderID()
	e.setOrderWindow(orderA, start, end)
	e.reportEnergy(orderA, 10000, clock.Now())
	e.app.realtimeChargePass()
	if _, err := e.db.Exec(`UPDATE orders SET energy_final=1 WHERE id=?`, orderA); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderA); err != nil {
		t.Fatalf("settle A: %v", err)
	}
	amountA := e.orderAmount(orderA)

	// ── 订单 B：同样的起止时间与电量，但不跑实时扣减 ──
	code, _ = e.startCharge(e.gunID2)
	if code != http.StatusOK {
		t.Fatalf("start charge B status=%d", code)
	}
	orderB := e.lastOrderID()
	e.setOrderWindow(orderB, start, end)
	e.reportEnergy(orderB, 10000, clock.Now())
	if _, err := e.db.Exec(`UPDATE orders SET energy_final=1 WHERE id=?`, orderB); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderB); err != nil {
		t.Fatalf("settle B: %v", err)
	}
	amountB := e.orderAmount(orderB)

	if amountA != amountB {
		t.Fatalf("实时扣减改变了最终账单：实时路径 %d 分，非实时路径 %d 分", amountA, amountB)
	}
	// 免单 30 分钟 / 总时长 120 分钟 → 可计费占比 75%；
	// 电费 1000 分 → 折减后 750 分；服务费 200 分；合计 950 分。
	if amountA != 950 {
		t.Fatalf("最终账单 %d 分，want 950（免单折减后的口径）", amountA)
	}
	e.assertAllInvariants("两单结算后")
}

// TestRealtimeChargeSettleOnlyChargesDifference 结算只补扣差额，不二次扣款。
func TestRealtimeChargeSettleOnlyChargesDifference(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 先按 5 度电实时扣 600 分。
	e.reportEnergy(orderID, 5000, clock.Now())
	e.app.realtimeChargePass()
	if w := e.wallet(); w.Balance != 9400 {
		t.Fatalf("实时扣费后余额 %d 分，want 9400", w.Balance)
	}

	// 桩端终值 8 度电：最终账单 800+160=960 分，差额 360 分。
	e.reportEnergy(orderID, 8000, clock.Now())
	if _, err := e.db.Exec(`UPDATE orders SET energy_final=1,end_at=? WHERE id=?`,
		clock.NowString(), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	if got := e.orderAmount(orderID); got != 960 {
		t.Fatalf("最终账单 %d 分，want 960", got)
	}
	if w := e.wallet(); w.Balance != 9400-360 {
		t.Fatalf("结算后余额 %d 分，want %d（只应补扣差额 360）", w.Balance, 9400-360)
	}
	e.assertAllInvariants("结算补扣差额后")
}

// TestRealtimeChargeSettleIsIdempotent 重复结算不会二次扣款。
func TestRealtimeChargeSettleIsIdempotent(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()
	e.reportEnergy(orderID, 5000, clock.Now())
	e.app.realtimeChargePass()
	if _, err := e.db.Exec(`UPDATE orders SET energy_final=1,end_at=? WHERE id=?`,
		clock.NowString(), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	afterFirst := e.wallet().Balance
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("repeat settle: %v", err)
	}
	if got := e.wallet().Balance; got != afterFirst {
		t.Fatalf("重复结算导致二次扣款：余额 %d 分 → %d 分", afterFirst, got)
	}
	e.assertAllInvariants("重复结算后")
}

// TestRealtimeChargeSettleRefundsOverpaid 结算时多收的钱会退回给用户。
//
// 场景：桩端上报的结束时间早于平台时钟（现场对时偏差），
// 按最终时长算出的账单低于已实时扣减的金额 —— 此时必须退款，
// 否则用户会被多收钱，且账实一致不变量会挂。
func TestRealtimeChargeSettleRefundsOverpaid(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	if _, err := e.db.Exec(`UPDATE stations SET free_minutes=30 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 平台时钟看已经过去 60 分钟：可计费 30/60 → 电费折半 500 + 服务费 200 = 700 分。
	start := clock.Now().Add(-60 * time.Minute)
	e.setOrderWindow(orderID, start, start)
	e.reportEnergy(orderID, 10000, clock.Now())
	e.app.realtimeChargePass()
	if w := e.wallet(); w.Balance != 10000-700 {
		t.Fatalf("实时扣费后余额 %d 分，want %d", w.Balance, 10000-700)
	}

	// 桩端结束时间只算 30 分钟：整单落在免单窗口内 → 电费全免，只剩服务费 200 分。
	if _, err := e.db.Exec(`UPDATE orders SET energy_final=1,end_at=? WHERE id=?`,
		clock.Format2(start.Add(30*time.Minute)), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	if got := e.orderAmount(orderID); got != 200 {
		t.Fatalf("最终账单 %d 分，want 200（免单后只剩服务费）", got)
	}
	// 多收的 500 分必须退回：10000 - 200 = 9800。
	if w := e.wallet(); w.Balance != 9800 {
		t.Fatalf("结算退款后余额 %d 分，want 9800", w.Balance)
	}
	e.assertAllInvariants("退款结算后")
}

// TestMyChargingOrdersReturnsLiveAmount 用户端实时金额接口。
func TestMyChargingOrdersReturnsLiveAmount(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()
	e.reportEnergy(orderID, 5000, clock.Now())
	e.app.realtimeChargePass()

	userSession := Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}
	code, resp := e.call(userSession, http.MethodGet, "/api/my/charging", "")
	if code != http.StatusOK {
		t.Fatalf("my/charging status=%d body=%v", code, resp)
	}
	data := dataOf(t, resp)
	list, ok := data["orders"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("my/charging 未返回充电中的订单：%v", data["orders"])
	}
	row, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("订单结构异常：%v", list[0])
	}
	if v, _ := row["liveAmountCents"].(float64); int64(v) != 600 {
		t.Fatalf("liveAmountCents=%v，want 600", row["liveAmountCents"])
	}
	if v, _ := row["energyWh"].(float64); int64(v) != 5000 {
		t.Fatalf("energyWh=%v，want 5000", row["energyWh"])
	}
	// 可用余额 = 账面 9400 - 预扣冻结 2000。
	if v, _ := data["availableCents"].(float64); int64(v) != 7400 {
		t.Fatalf("availableCents=%v，want 7400", data["availableCents"])
	}
}

// TestListOrdersExposesLiveAmount 订单列表也带实时金额，用户端列表页同样能显示。
func TestListOrdersExposesLiveAmount(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()
	e.reportEnergy(orderID, 5000, clock.Now())
	e.app.realtimeChargePass()

	userSession := Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1}
	code, resp := e.call(userSession, http.MethodGet, "/api/my/orders", "")
	if code != http.StatusOK {
		t.Fatalf("my/orders status=%d body=%v", code, resp)
	}
	list, ok := resp["data"].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("my/orders 未返回订单：%v", resp["data"])
	}
	row, _ := list[0].(map[string]any)
	if v, _ := row["liveAmountCents"].(float64); int64(v) != 600 {
		t.Fatalf("liveAmountCents=%v，want 600", row["liveAmountCents"])
	}
	// 充电中 amount_cents 仍为 0 —— 营收口径不受未完成订单影响。
	if v, _ := row["amountCents"].(float64); int64(v) != 0 {
		t.Fatalf("充电中 amountCents=%v，want 0（未结算订单不计入营收）", row["amountCents"])
	}
}
