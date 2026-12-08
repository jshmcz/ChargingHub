package app

import (
	"database/sql"
	"errors"
	"fmt"
)

// 余额预扣（pre-authorization / 冻结）机制。
//
// 为什么需要：
//
//  1. 「余额够启动」不等于「这笔钱够付这次充电」。
//     用户余额 100 元，可以同时在 3 个枪上启动充电，每单最终都可能消费上百元，
//     结算时余额被扣成负数、依赖透支上限兜底，属于事后补救。
//     预扣把「启动时的承诺金额」先冻结下来，可用余额随之下降，
//     并发开充时第二单会因为可用余额不足而被直接拒绝。
//
//  2. 冻结的钱不能被退款带走。
//     退款路径虽然已有「存在未关闭订单则拒绝退款」的粗粒度拦截，
//     但它拦不住「订单已停止、尚未结算」这段窗口 —— 钱已经被用掉了，
//     此时退款会把余额抽走，结算时只能透支。预扣把这笔钱标记为「已占用」，
//     退款检查改为按可用余额判定。
//
//  3. 断电阈值必须看「可用余额」。
//     冻结中的钱不能用于继续消费，若断电只看账面余额，
//     用户可以在多个桩上同时充电，把同一笔余额重复承诺给多个订单。
//
// 口径约定：
//   - 可用余额 = balance_cents - frozen_cents
//   - 预扣金额由场站配置（stations.pre_auth_cents），0 表示不预扣（保持旧行为）
//   - 结算时先冲销预扣（解冻），再按实际消费扣款，两者同一事务
//   - 订单作废/取消时解冻；已结算订单不会重复解冻（pre_auth_released 标记）

// walletBalance 钱包余额快照。
type walletBalance struct {
	WalletID  int64
	Balance   int64 // 账面余额
	Frozen    int64 // 已被预扣冻结
	Available int64 // 可用余额 = Balance - Frozen
	Credit    int64 // 授信/透支额度，0 表示用全局默认
}

// overdraftLimit 返回该钱包允许的最大透支额度（负余额下限）。
// 优先级：钱包自定义额度 > 场站配置 > 全局默认。
func (w walletBalance) overdraftLimit(stationLimit int64) int64 {
	if w.Credit > 0 {
		return w.Credit
	}
	if stationLimit > 0 {
		return stationLimit
	}
	return settleOverdraftLimitCents
}

// walletBalanceOf 读取钱包余额快照（含冻结额）。
func (a *App) walletBalanceOf(tenantID, tuID int64) (walletBalance, error) {
	var w walletBalance
	err := a.DB.QueryRow(`SELECT id,balance_cents,frozen_cents,credit_limit_cents
		FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, tenantID, tuID).
		Scan(&w.WalletID, &w.Balance, &w.Frozen, &w.Credit)
	if err != nil {
		return w, err
	}
	w.Available = w.Balance - w.Frozen
	return w, nil
}

// freezePreAuth 在事务内冻结预扣金额。
//
// 守卫条件 `balance_cents - frozen_cents >= ?`：可用余额必须够冻结，
// 否则更新 0 行 —— 这条守卫让并发启动的两笔预扣不可能把同一份余额重复承诺。
func freezePreAuth(tx *sql.Tx, walletID, amount int64) error {
	if amount <= 0 {
		return nil
	}
	res, err := tx.Exec(`UPDATE wallets SET frozen_cents=frozen_cents+?,updated_at=?
		WHERE id=? AND balance_cents-frozen_cents>=?`, amount, now(), walletID, amount)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("可用余额不足，无法预扣 %s", moneyText(amount))
	}
	return nil
}

// releasePreAuth 在事务内冲销预扣（解冻）。
//
// 用 CASE 而不是直接减：冻结额可能因为历史数据/人工改动而与订单记录不一致，
// 直接减会算出负冻结额。可用余额 = 账面余额 - 冻结额，负冻结会让可用余额虚高。
func releasePreAuth(tx *sql.Tx, walletID, amount int64) error {
	if amount <= 0 {
		return nil
	}
	_, err := tx.Exec(`UPDATE wallets SET frozen_cents=CASE WHEN frozen_cents>=? THEN frozen_cents-? ELSE 0 END,
		updated_at=? WHERE id=?`, amount, amount, now(), walletID)
	return err
}

// preAuthAmount 返回本次启动应预扣的金额。
// 场站未配置（0）时不预扣，保持原有行为 —— 预扣是可选开关，不是强制项。
func preAuthAmount(station Station) int64 {
	if station.PreAuthCents < 0 {
		return 0
	}
	return station.PreAuthCents
}

// freezeAndCreateOrder 在**同一个事务**内完成三件事：
// 冻结预扣金额 → 建订单 → 把预扣额记到订单上。
//
// 必须同事务：冻结成功但订单没建成，会留下一笔永远解冻不掉的冻结额，
// 用户的钱被「吃掉」，且没有任何订单可以追溯。
func (a *App) freezeAndCreateOrder(tenantID, stationID, gunID, tuID, reservationID, preAuth int64) (int64, error) {
	tx, err := a.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if preAuth > 0 {
		var walletID int64
		err = tx.QueryRow(`SELECT id FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, tenantID, tuID).Scan(&walletID)
		if err != nil {
			return 0, fmt.Errorf("钱包不存在，无法预扣")
		}
		if err = freezePreAuth(tx, walletID, preAuth); err != nil {
			return 0, err
		}
	}
	res, err := tx.Exec(`INSERT INTO orders(tenant_id,station_id,gun_id,tenant_user_id,reservation_id,status,start_at,pre_auth_cents,created_at)
		VALUES(?,?,?,?,?,'charging',?,?,?)`, tenantID, stationID, gunID, tuID, reservationID, now(), preAuth, now())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// releaseOrderPreAuth 冲销订单的预扣并标记已冲销。
// 用于订单作废（不再结算）的场景；结算路径在 settleOrder 的事务里单独处理。
func (a *App) releaseOrderPreAuth(tx *sql.Tx, orderID, walletID, preAuth int64) error {
	if preAuth <= 0 {
		return nil
	}
	if err := releasePreAuth(tx, walletID, preAuth); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE orders SET pre_auth_released=1 WHERE id=? AND pre_auth_released=0`, orderID)
	return err
}

// settlePreAuthInTx 在结算事务内冲销该订单的预扣。
//
// 只在 pre_auth_released=0 时解冻，保证幂等：
// 重复结算（幂等命中已有流水）或结算重试都不会把冻结额减成负数、
// 也不会把别的订单的冻结额误释放。
func (a *App) settlePreAuthInTx(tx *sql.Tx, orderID, walletID int64) error {
	var preAuth int64
	var released int
	err := tx.QueryRow(`SELECT pre_auth_cents,pre_auth_released FROM orders WHERE id=?`, orderID).Scan(&preAuth, &released)
	if err != nil {
		return err
	}
	if preAuth <= 0 || released == 1 {
		return nil
	}
	return a.releaseOrderPreAuth(tx, orderID, walletID, preAuth)
}

// errNoWallet 表示钱包不存在。
var errNoWallet = errors.New("钱包不存在")
