package app

import (
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/jshmcz/ChargingHub/internal/clock"
)

// 充电实时扣费（实时扣减）。
//
// ── 为什么需要 ────────────────────────────────────────────────
//
// 改造前的账务是「两段式」：启动时冻结一笔预扣，充电过程中钱包余额**分毫不动**，
// 直到订单结束才一次性结算扣款。带来三个直接后果：
//
//  1. 用户端看不到「充到一半花了多少钱」。
//     商业充电桩（特来电/星星充电等）在充电页实时显示已消费金额，
//     本系统 H5 的「当前金额」在充电中恒为 ¥0.00 —— 用户无法判断还要充多久、
//     兜里还剩多少钱，只能等结算完才知道，投诉与客服压力都很大。
//
//  2. 「余额低于断电阈值自动断电」形同虚设。
//     断电判定看的是可用余额 = 账面余额 - 冻结额，而充电中账面余额不变，
//     于是同一笔余额可以被反复「看到」，阈值永远不触发。
//
//  3. 多订单超支。
//     启动只校验「可用余额 ≥ 启动门槛 + 预扣」，预扣默认为 0，
//     于是余额 100 元的用户可以同时在 3 把枪上开充，每单都可能消费上百元，
//     结算时依次扣款必然透支，只能靠透支上限兜底（事后补救，不是事前预防）。
//
// 实时扣费把「承诺」变成「已付」：钱包余额随电量实时下降，
// 断电阈值真正生效，多订单同时开充也花不超余额，用户端也能实时看到已花费金额。
//
// ── 口径 ──────────────────────────────────────────────────────
//
// 实时金额 = calcCharge（按累计电量）+ applyFeeRules（按**已经过去的时长**），
// 也就是「如果此刻拔枪，账单会是多少」。与最终结算走的是**同一套**函数，
// 因此两者口径一致，不会出现「实时显示一个价、结算另一个价」。
//
// 免单/起步/封顶三项是订单级规则，实时阶段总时长未知，用已过去时长折算：
//   - 免单：窗口内电费为 0（用户看到的就是 ¥0.00，与运营承诺一致）；
//   - 起步价：保底，用户从第一刻起就能看到最低消费；
//   - 封顶：电费到顶后不再增长，用户能提前看到「已经封顶」。
//
// 结算时按最终电量与最终时长重算，差额（可正可负）一次性补扣或退回，
// **最终账单金额与改造前完全一致**（免单/起步/封顶的既有断言不受影响）。
//
// ── 精度 ──────────────────────────────────────────────────────
//
// TOU 模式是「各段累加分子、末段统一整除一次」。若实时扣减每次独立整除，
// 与最终结算会产生分位误差（48 段最多差 40 多分/单）。
// 因此实时扣减**不单独算增量**，而是每次都从第一段重新累计出总额，
// 再用「总额 - 已扣额」作为本轮增量：与最终结算共用同一套取整逻辑，分位不丢。

// realtimeDeductThresholdCents 实时扣费的最小入账金额（分），即 1 元。
//
// 为什么不是每轮调度都记一笔流水：
// 调度器 10 秒一轮，一笔 2 小时的充电会产生 700 多条流水，
// 用户的账单列表会被「充电实时扣费」刷屏，而每笔只有几毛钱。
//
// 这里的取舍是「钱包精度」换「流水条数」：
//   - 余额最多滞后 1 元 —— 相对于场站动辄几十元的断电阈值可以忽略，
//     防超支能力不受影响；
//   - 流水条数降到「订单金额 ÷ 1 元」量级；
//   - 用户端展示的金额完全不受影响：那是 live_amount_cents，每轮都更新。
const realtimeDeductThresholdCents = 100

// realtimeChargePass 充电实时扣费主循环。
//
// 由调度器每 10 秒调用一次（与断电阈值检查同一轮，先扣费后判阈值，
// 这样阈值判定看到的是刚扣完钱的余额）。
//
// 为什么放在 app 层而不是设备网关：
//   - 网关（internal/device）不依赖 app，app 也不依赖网关，
//     把扣费放进网关需要新增跨包注入接口，且桩端 0x13 遥测频率
//     （通常 30~60 秒一次）本来就不比调度器快，放在网关没有精度收益；
//   - 扣费要用费率快照、分时取整、免单/起步/封顶规则、透支上限、
//     幂等单号 —— 这些全在 app 层，网关侧等于把整套计费复制一遍。
func (a *App) realtimeChargePass() {
	// 先把待处理订单读出来并**关闭结果集**：DB 连接池只有 1 个连接，
	// 事务持有连接时再发查询会直接死锁。
	rows, err := a.DB.Query(`SELECT id FROM orders WHERE status='charging' LIMIT 500`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()

	for _, id := range ids {
		if err := a.realtimeChargeOrder(id); err != nil {
			a.logf("realtime charge order %d failed: %v", id, err)
		}
	}
}

// realtimeChargeOrder 对一笔充电中的订单执行一次实时扣费。
func (a *App) realtimeChargeOrder(orderID int64) error {
	tx, err := a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var tenantID, tuID, stationID, energyWh, paid, live, seq int64
	var snapshotRaw, startAt string
	var stationOverdraft int64
	// 状态过滤放在事务内：0x3B 到达后订单已转 pending_settle，
	// 这时不能再实时扣钱 —— 那笔钱由结算一次性算清。
	err = tx.QueryRow(`SELECT o.tenant_id,o.tenant_user_id,o.station_id,o.energy_wh,o.tariff_snapshot,o.start_at,
		o.realtime_paid_cents,o.live_amount_cents,o.realtime_seq,COALESCE(s.max_overdraft_cents,0)
		FROM orders o LEFT JOIN stations s ON s.id=o.station_id
		WHERE o.id=? AND o.status='charging'`, orderID).
		Scan(&tenantID, &tuID, &stationID, &energyWh, &snapshotRaw, &startAt,
			&paid, &live, &seq, &stationOverdraft)
	if err != nil {
		return err
	}

	snap, hasSnap := parseSnapshot(snapshotRaw)
	if !hasSnap {
		// 老订单没有快照（空串），回退到场站当前费率，与结算路径一致。
		snap, err = loadStationTariff(tx, stationID)
		if err != nil {
			return err
		}
	}
	bd, err := calcCharge(tx, orderID, energyWh, snap)
	if err != nil {
		return err
	}
	// 免单/起步/封顶按「已经过去的时长」折算 —— 实时金额就是
	// 「此刻拔枪会收多少钱」。规则同样取自冻结的费率快照。
	applyFeeRules(&bd, feeRulesFromSnapshot(snap), elapsedChargeMinutes(startAt))
	liveAmount := bd.EnergyFeeCents + bd.ServiceFeeCents
	if liveAmount < 0 {
		liveAmount = 0
	}
	// 实时金额只增不减：任何异常（分时重切、遥测回退）都不该让用户看到
	// 「已经花的钱突然变少」。真出现多收的部分，结算时会退回去。
	if liveAmount < live {
		liveAmount = live
	}

	pending := liveAmount - paid
	if pending < realtimeDeductThresholdCents {
		// 未达最小入账金额：只更新展示金额，不动钱包。
		if liveAmount != live {
			if _, err = tx.Exec(`UPDATE orders SET live_amount_cents=? WHERE id=?`, liveAmount, orderID); err != nil {
				return err
			}
		}
		return tx.Commit()
	}

	var walletID, balance, frozen, credit int64
	err = tx.QueryRow(`SELECT id,balance_cents,frozen_cents,credit_limit_cents FROM wallets
		WHERE tenant_id=? AND tenant_user_id=?`, tenantID, tuID).
		Scan(&walletID, &balance, &frozen, &credit)
	if err != nil {
		return err
	}
	// 实时扣费只扣到余额为 0 为止，不把余额扣成负数：
	// 透支是**结算**阶段的兜底机制（结算会走透支上限、退避重试与告警），
	// 充电过程中把余额扣成负数会让用户看到的余额凭空变负，
	// 而这负数最终仍由结算按同一套透支规则处理，此处提前透支纯属画蛇添足。
	deduct := pending
	if deduct > balance {
		deduct = balance
	}
	if deduct <= 0 {
		// 余额已见底：不再扣款。断电阈值检查在同一轮里会把订单停下来，
		// 剩余消费由结算按透支规则处理。
		if _, err = tx.Exec(`UPDATE orders SET live_amount_cents=? WHERE id=?`, liveAmount, orderID); err != nil {
			return err
		}
		return tx.Commit()
	}

	newBalance := balance - deduct
	// 幂等单号：RT:<订单号>:<序号>。
	// 客户端无法占用这个命名空间 —— 客户端单号会被加上「类型:租户ID:」前缀
	// （见 normalizeBizNo），不可能等于 RT:<数字>:<数字>。
	bizNo := "RT:" + strconv.FormatInt(orderID, 10) + ":" + strconv.FormatInt(seq+1, 10)
	remark := fmt.Sprintf("充电实时扣费（累计 %.2f 度）", float64(energyWh)/1000.0)
	if _, err = tx.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(?,?,?, 'consume', ?,?, 'realtime_charge', '', ?, 0, ?, ?)`,
		tenantID, walletID, tuID, -deduct, newBalance, remark, bizNo, now()); err != nil {
		return err
	}
	// 余额用原子扣减并带守卫：避免并发下的读-改-写丢更新，
	// 也保证余额不会被扣成负数。
	res, err := tx.Exec(`UPDATE wallets SET balance_cents=balance_cents-?,updated_at=?
		WHERE id=? AND balance_cents>=?`, deduct, now(), walletID, deduct)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("实时扣费失败：钱包余额已被并发修改")
	}
	if _, err = tx.Exec(`UPDATE orders SET realtime_paid_cents=realtime_paid_cents+?,realtime_seq=realtime_seq+1,
		live_amount_cents=? WHERE id=?`, deduct, liveAmount, orderID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.logf("realtime charge order=%d tenant=%d user=%d energyWh=%d deduct=%d balance=%d->%d live=%d",
		orderID, tenantID, tuID, energyWh, deduct, balance, newBalance, liveAmount)
	return nil
}

// reapFailedStartOrders 收口「桩端拒绝启机」的 stopped 订单资金。
//
// 背景：设备网关在桩回 0x33 失败（未插枪/枪已在充电/设备故障/离线）时，
// 会把订单置为 stopped、枪置 idle。但 stopped 既不在结算调度器的处理范围
// （只扫 pending_settle），也不在实时扣费范围（只扫 charging），
// 成了一个「资金黑洞」：
//   - 预扣冻结额永久挂在钱包上，用户可用余额归零，退款又被 frozen>0 硬拦；
//   - 实时扣减已经扣走的钱没有任何退回路径（启机失败根本没充上电）；
//   - 预约单仍是 active，gunBusy 判枪忙、cancelReservation 又只允许 pending，
//     该枪永久锁死。
//
// 这里在 app 层统一收口（设备网关不依赖 app，账本不变量只由 app 负责）：
// 事务内解冻预扣 + 退回实时已扣款（写正数 consume 流水，保证 I1 成立）
// + 关预约 + 打冲销标记。单号 FS<订单号> 由服务端生成，客户端无法占用。
func (a *App) reapFailedStartOrders() {
	rows, err := a.DB.Query(`SELECT o.id,o.tenant_id,o.tenant_user_id,
		COALESCE(o.pre_auth_cents,0),o.pre_auth_released,COALESCE(o.realtime_paid_cents,0),o.gun_id
		FROM orders o WHERE o.status='stopped' AND (o.pre_auth_released=0 OR COALESCE(o.realtime_paid_cents,0)>0)
		LIMIT 200`)
	if err != nil {
		return
	}
	type failed struct {
		id, tid, tu, preAuth, released, paid, gunID int64
	}
	var list []failed
	for rows.Next() {
		var f failed
		if rows.Scan(&f.id, &f.tid, &f.tu, &f.preAuth, &f.released, &f.paid, &f.gunID) == nil {
			list = append(list, f)
		}
	}
	rows.Close()

	for _, f := range list {
		if err := a.closeFailedStart(f); err != nil {
			a.logf("failed-start order %d cleanup deferred: %v", f.id, err)
		}
	}
}

// closeFailedStart 对单笔 stopped 订单做原子资金收口。
func (a *App) closeFailedStart(f struct {
	id, tid, tu, preAuth, released, paid, gunID int64
}) error {
	tx, err := a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var wid, balance int64
	if err = tx.QueryRow(`SELECT id,balance_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`,
		f.tid, f.tu).Scan(&wid, &balance); err != nil {
		return err
	}

	// 1) 解冻预扣。冻结额不是余额，不写流水，I1 不受影响。
	if f.released == 0 && f.preAuth > 0 {
		if err = releasePreAuth(tx, wid, f.preAuth); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE orders SET pre_auth_released=1 WHERE id=? AND pre_auth_released=0`, f.id); err != nil {
			return err
		}
	} else if f.released == 0 && f.preAuth == 0 {
		// 没有预扣也要打收口标记：否则默认场站（preAuth=0）下启机失败且
		// 首轮实时扣费前的订单，pre_auth_released 恒为 0，会被 reapFailedStartOrders
		// 每 10 秒重复扫出，制造无效事务与日志刷屏；累积超过 LIMIT 200 后
		// 真正需要退款的订单会被饿死。这里借该字段兼作「失败启动已收口」标记。
		if _, err = tx.Exec(`UPDATE orders SET pre_auth_released=1 WHERE id=? AND pre_auth_released=0`, f.id); err != nil {
			return err
		}
	}

	// 2) 退回已实时扣走的钱。启机失败意味着用户根本没用上电，
	//    这笔钱必须原样退回。流水金额为正、余额增加，kind 仍记 consume
	//    （与结算阶段「多收退回」同口径），保证 Σ流水仍等于实际消费。
	if f.paid > 0 {
		bizNo := "FS" + strconv.FormatInt(f.id, 10)
		var exists int64
		err = tx.QueryRow(`SELECT id FROM wallet_ledgers WHERE tenant_id=? AND biz_no=?`, f.tid, bizNo).Scan(&exists)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == sql.ErrNoRows {
			after := balance + f.paid
			if _, err = tx.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
				method,voucher_no,remark,operator_id,biz_no,created_at)
				VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, f.tid, wid, f.tu, "consume", f.paid, after,
				"system", "", "启机失败退回实时扣款", 0, bizNo, now()); err != nil {
				return err
			}
			if _, err = tx.Exec(`UPDATE wallets SET balance_cents=balance_cents+?,updated_at=? WHERE id=?`,
				f.paid, now(), wid); err != nil {
				return err
			}
		}
		// 避免下一轮重复退：把 orders.realtime_paid_cents 清零。
		if _, err = tx.Exec(`UPDATE orders SET realtime_paid_cents=0,live_amount_cents=0 WHERE id=?`, f.id); err != nil {
			return err
		}
	}

	// 3) 关预约：stopped 订单对应的预约若为 active，gunBusy 会一直判枪忙。
	if _, err = tx.Exec(`UPDATE reservations SET status='cancelled',closed_at=? WHERE gun_id=? AND status='active'`,
		now(), f.gunID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.logf("failed-start order %d cleaned: preAuth=%d paid=%d tenant=%d user=%d",
		f.id, f.preAuth, f.paid, f.tid, f.tu)
	return nil
}

// elapsedChargeMinutes 计算订单从开始到现在已经过去的分钟数。
//
// 与 orderDurationMinutes 的区别：后者算 start→end（结算用），
// 这里算 start→now（充电中用）。start_at 为空或解析失败返回 0（时长未知），
// 此时免单时长无法折算，其余规则照常 —— 与结算路径的容错口径一致。
func elapsedChargeMinutes(startAt string) int64 {
	if startAt == "" {
		return 0
	}
	start, err := time.Parse(time.RFC3339, startAt)
	if err != nil {
		return 0
	}
	d := clock.Now().Sub(start)
	if d <= 0 {
		return 0
	}
	return int64(d / time.Minute)
}
