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
// 冻结预扣金额 → 建订单（并冻结费率快照）→ 把预扣额记到订单上。
//
// 必须同事务：冻结成功但订单没建成，会留下一笔永远解冻不掉的冻结额，
// 用户的钱被「吃掉」，且没有任何订单可以追溯。
//
// 费率快照也在此冻结：订单一旦建立，计费口径就固定为「按下单时的价」，
// 运营之后改价不影响这单。
func (a *App) freezeAndCreateOrder(tenantID, stationID, gunID, tuID, reservationID, preAuth int64) (int64, error) {
	tx, err := a.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// 快照要在事务内读，避免与并发改价之间出现「读到一半的费率」。
	// 场站行可能已被删除（理论上不会），此时快照留空，结算时回退到当前费率。
	snapRaw := ""
	snap, terr := loadStationTariff(tx, stationID)
	if terr == nil {
		snapRaw = snapshotJSON(snap)
	} else if terr != sql.ErrNoRows {
		return 0, terr
	}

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
	res, err := tx.Exec(`INSERT INTO orders(tenant_id,station_id,gun_id,tenant_user_id,reservation_id,status,start_at,pre_auth_cents,tariff_snapshot,created_at)
		VALUES(?,?,?,?,?,'charging',?,?,?,?)`, tenantID, stationID, gunID, tuID, reservationID, now(), preAuth, snapRaw, now())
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

// reservedAmountInTx 折算该用户在未闭合订单上「还需要扣多少钱」（分）。
//
// 退款必须保留这笔钱，否则用户退走余额后，订单结算时只能透支 ——
// 而透支上限用尽后订单会永久挂在待结算，退款也被永久阻塞，用户两头被卡。
//
// 三类未闭合订单的折算规则：
//   - charging（充电中）：按当前表计电量 + 场站损耗与电价预估最终消费；
//   - pending_settle 且 energy_final=1（0x3B 已确认终值）：按该电量精确预估；
//   - pending_settle 且 energy_final=0（用户刚停止、0x3B 未到）：
//     电量尚未确认，用启动时的预扣额保守估算 —— 预扣额是启动时承诺的最低消费。
//
// 预扣额已在 wallets.frozen_cents 中冻结，退款路径会先检查 frozen>0，
// 因此这里只统计「冻结之外还要追加的金额」。
//
// 实时扣减对账（重要）：
//
//	充电过程中钱包已按电量实时扣过钱（orders.realtime_paid_cents），
//	那部分钱**已经不在余额里**，不能再算作「还要扣」——
//	否则用户余额明明还够却被判定为不足以覆盖待结算金额，平白退不了款。
//	因此预估金额统一减去该订单已实时扣减的额度。
func (a *App) reservedAmountInTx(tx *sql.Tx, tenantID, tuID int64) (int64, error) {
	rows, err := tx.Query(`SELECT o.id,o.energy_wh,o.energy_final,o.pre_auth_cents,o.pre_auth_released,
		COALESCE(o.realtime_paid_cents,0),COALESCE(o.live_amount_cents,0),
		COALESCE(s.price_cents_per_kwh,0),COALESCE(s.service_fee_cents_per_kwh,0),COALESCE(s.loss_percent,0)
		FROM orders o LEFT JOIN stations s ON s.id=o.station_id
		WHERE o.tenant_id=? AND o.tenant_user_id=? AND o.status IN ('charging','pending_settle')`, tenantID, tuID)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var total int64
	for rows.Next() {
		var id, energyWh, preAuth, preAuthRel, realtimePaid, liveAmount, price, svc int64
		var energyFin int
		var loss float64
		if err = rows.Scan(&id, &energyWh, &energyFin, &preAuth, &preAuthRel, &realtimePaid, &liveAmount, &price, &svc, &loss); err != nil {
			return 0, err
		}
		// 预扣额已被冻结的部分不重复计入：frozen 检查已覆盖。
		if preAuthRel == 0 {
			total += preAuth
		}
		// 电量已终值确认（0x3B 已到）：按电量与单价精确预估最终账单。
		if energyFin == 1 && energyWh > 0 {
			billed := energyWh
			if loss > 0 {
				billed = int64(float64(energyWh) * (1 + loss/100))
			}
			remaining := billed*price/1000 + billed*svc/1000 - realtimePaid
			if remaining > 0 {
				total += remaining
			}
		} else if liveAmount > realtimePaid {
			// 电量未确认（charging / 用户刚停止等 0x3B）：
			// 早期这里直接跳过预估，默认场站 preAuth=0 时预留额度为 0，
			// 用户可把余额退到 0，而实时扣减已无来源、结算全额补扣必然透支。
			// live_amount_cents 是调度器按同一套计费规则算出的「此刻拔枪账单」，
			// 减去已实时扣走的 realtime_paid_cents 才是还需预留的金额。
			total += liveAmount - realtimePaid
		}
	}
	if err = rows.Err(); err != nil {
		return 0, err
	}
	return total, nil
}

// errNoWallet 表示钱包不存在。
var errNoWallet = errors.New("钱包不存在")
