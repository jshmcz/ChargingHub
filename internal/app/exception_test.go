package app

import (
	"net/http"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/clock"
)

// 本文件聚焦「异常/边界场景」——那些代码里写了保护分支、
// 但此前没有自动化测试锁住的行为。用途是防止后续改动无意间破坏这些兜底。
//
// 覆盖清单：
//  1. 遥测电量回退时，用户看到的实时金额只增不减；
//  2. 0x3B 到达后订单转 pending_settle，实时扣费必须跳过（钱由结算一次算清）；
//  3. 结算幂等中断崩溃：流水已写但订单状态未 settled 时重跑，补状态+冲销预扣、不二次扣款；
//  4. releasePreAuth 的脏数据守卫：冻结额小于预扣时冲销不得产生负冻结；
//  5. 断电阈值边界：余额恰好等于阈值不停止，低于阈值才停止。

// TestRealtimeLiveAmountNeverDecreases 遥测电量回退时实时金额只增不减。
//
// realtimeChargeOrder 里有 `if liveAmount < live { liveAmount = live }` 保护：
// 分时重切、桩端表计回退都不该让用户看到「已经花的钱突然变少」。
// 多收的部分在结算时按差额退回，实时阶段只做单向展示。
func TestRealtimeLiveAmountNeverDecreases(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(20000)

	if code, _ := e.startCharge(e.gunID); code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 先上报 5 度电：电费 500 + 服务费 100 = 600 分。
	e.reportEnergy(orderID, 5000, clock.Now())
	e.app.realtimeChargePass()
	_, liveHigh := e.orderRealtime(orderID)
	if liveHigh != 600 {
		t.Fatalf("首次实时金额=%d，want 600", liveHigh)
	}

	// 桩端表计回退到 2 度电（异常）：算出 240 分，但展示金额不得下降。
	e.reportEnergy(orderID, 2000, clock.Now())
	e.app.realtimeChargePass()
	_, liveAfter := e.orderRealtime(orderID)
	if liveAfter != liveHigh {
		t.Fatalf("遥测回退后实时金额从 %d 变成 %d，发生了倒退", liveHigh, liveAfter)
	}
	// 回退不该新增扣款（pending = 600-600 = 0 < 1 元入账门槛）。
	n, _ := e.realtimeLedgerRows(orderID)
	if n != 1 {
		t.Fatalf("遥测回退产生了额外扣费流水 %d 笔，want 1", n)
	}
	e.assertAllInvariants("遥测回退后")
}

// TestRealtimeSkipsPendingSettleOrder 0x3B 到达后订单转 pending_settle，
// 实时扣费必须跳过——那笔钱由结算按最终账单一次算清。
//
// realtimeChargePass 只扫 status='charging'，realtimeChargeOrder 在事务内
// 再次用 `WHERE status='charging'` 过滤，防止「读出来之后状态变了」的竞态。
func TestRealtimeSkipsPendingSettleOrder(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(20000)

	if code, _ := e.startCharge(e.gunID); code != http.StatusOK {
		t.Fatalf("start charge status=%d", code)
	}
	orderID := e.lastOrderID()

	// 模拟 0x3B：终值 5 度电 + 转 pending_settle。
	e.reportEnergy(orderID, 5000, clock.Now())
	if _, err := e.db.Exec(`UPDATE orders SET status='pending_settle',energy_final=1,end_at=? WHERE id=?`,
		clock.NowString(), orderID); err != nil {
		t.Fatal(err)
	}

	// 即便还有更高的遥测电量上报（桩端残留数据），pending_settle 也不该被实时扣费。
	e.reportEnergy(orderID, 9000, clock.Now())
	e.app.realtimeChargePass()

	paid, _ := e.orderRealtime(orderID)
	if paid != 0 {
		t.Fatalf("pending_settle 订单被实时扣费 %d 分，want 0", paid)
	}
	if w := e.wallet(); w.Balance != 20000 {
		t.Fatalf("pending_settle 订单扣了钱包：余额 %d，want 20000", w.Balance)
	}
	e.assertAllInvariants("跳过待结算订单")
}

// TestSettleCrashRecoveryClosesPreAuth 结算幂等中断崩溃恢复。
//
// 崩溃窗口：结算流水（CS<orderID>）已写入并提交，但同一事务里的
// 「订单转 settled + 冲销预扣」还没落库（例如进程在 commit 前后被杀）。
// 重跑结算时应命中幂等分支，补齐状态并冲销预扣，且绝不二次扣款。
func TestSettleCrashRecoveryClosesPreAuth(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 订单 5：10 度电 = 1000 分；预扣 500 分仍冻结、未冲销。
	seedOrder(t, db, 5, 1, 1, 1, 1, 10000, "pending_settle")
	if _, err := db.Exec(`UPDATE orders SET pre_auth_cents=500,pre_auth_released=0,energy_final=1,end_at=? WHERE id=5`,
		clock.NowString()); err != nil {
		t.Fatal(err)
	}
	// 模拟崩溃残留：钱包余额已扣 1000（9000），CS5 流水已写，但订单仍是 pending_settle、预扣仍冻结。
	if _, err := db.Exec(`UPDATE wallets SET balance_cents=9000,frozen_cents=500 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'consume',-1000,9000,'system','结算崩溃残留',0,'CS5','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	if err := a.settleOrder(5); err != nil {
		t.Fatalf("幂等恢复结算失败: %v", err)
	}

	var status string
	var released int
	var balance, frozen int64
	_ = db.QueryRow(`SELECT status,pre_auth_released FROM orders WHERE id=5`).Scan(&status, &released)
	_ = db.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE id=1`).Scan(&balance, &frozen)
	if status != "settled" {
		t.Fatalf("崩溃恢复未补结算状态：status=%s", status)
	}
	if released != 1 || frozen != 0 {
		t.Fatalf("崩溃恢复未冲销预扣：released=%d frozen=%d", released, frozen)
	}
	if balance != 9000 {
		t.Fatalf("崩溃恢复二次扣款：余额 %d，want 9000", balance)
	}
	// I1：初始 10000 + 结算流水 -1000 = 9000。
	var sum int64
	_ = db.QueryRow(`SELECT COALESCE(SUM(amount_cents),0) FROM wallet_ledgers WHERE tenant_id=1`).Scan(&sum)
	if 10000+sum != balance {
		t.Fatalf("I1 broken: 10000+%d != %d", sum, balance)
	}
}

// TestReleasePreAuthDirtyFrozen 冻结额脏数据守卫。
//
// releasePreAuth 用 CASE WHEN frozen>=? THEN frozen-? ELSE 0，
// 避免历史数据/人工改动导致冻结额小于订单预扣时，直接减出负冻结额
// （负冻结会让可用余额虚高，等于凭空多出一笔可花的钱）。
func TestReleasePreAuthDirtyFrozen(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 订单预扣 1000，但钱包冻结额因脏数据只有 300。
	seedOrder(t, db, 6, 1, 1, 1, 1, 0, "pending_settle")
	if _, err := db.Exec(`UPDATE orders SET pre_auth_cents=1000,pre_auth_released=0 WHERE id=6`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE wallets SET frozen_cents=300 WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	// 走结算路径（energy_wh=0 → 金额 0，纯冲销预扣场景）。
	if err := a.settleOrder(6); err != nil {
		t.Fatalf("settle failed: %v", err)
	}

	var frozen int64
	_ = db.QueryRow(`SELECT frozen_cents FROM wallets WHERE id=1`).Scan(&frozen)
	if frozen != 0 {
		t.Fatalf("脏数据冲销产生负冻结或被减成 %d，want 0", frozen)
	}
}

// TestStopThresholdBoundary 断电阈值边界：余额恰好等于阈值不停止，低于阈值才停止。
//
// 调度器用 `wb.Available < stopThreshold`（严格小于），阈值 2000 分是硬下限。
// 这个边界决定「最后 20 元是否允许继续充」，必须锁住防止被改成 <= 造成提前断电。
func TestStopThresholdBoundary(t *testing.T) {
	// 恰好等于阈值：不停止。
	{
		e := newScenarioEnv(t)
		if _, err := e.db.Exec(`UPDATE stations SET start_threshold_cents=0,pre_auth_cents=0,
			stop_threshold_cents=2000,warn_threshold_cents=0 WHERE id=1`); err != nil {
			t.Fatal(err)
		}
		e.seedBalance(2000)
		if code, _ := e.startCharge(e.gunID); code != http.StatusOK {
			t.Fatalf("start charge status=%d", code)
		}
		orderID := e.lastOrderID()
		e.app.schedulerTick()
		if got := e.orderStatus(orderID); got != "charging" {
			t.Fatalf("余额恰好等于阈值被误断电：status=%s", got)
		}
		e.db.Close()
	}
	// 低于阈值 1 分：停止。
	{
		e := newScenarioEnv(t)
		defer e.db.Close()
		if _, err := e.db.Exec(`UPDATE stations SET start_threshold_cents=0,pre_auth_cents=0,
			stop_threshold_cents=2000,warn_threshold_cents=0 WHERE id=1`); err != nil {
			t.Fatal(err)
		}
		e.seedBalance(1999)
		if code, _ := e.startCharge(e.gunID); code != http.StatusOK {
			t.Fatalf("start charge status=%d", code)
		}
		orderID := e.lastOrderID()
		e.app.schedulerTick()
		if got := e.orderStatus(orderID); got != "pending_settle" {
			t.Fatalf("余额低于阈值未断电：status=%s", got)
		}
	}
}
