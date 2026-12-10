package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"strconv"
	"time"
)

// settleOverdraftLimitCents 单笔结算允许的最大透支额度（分），即 200 元。
// 充值/退款都要求余额非负，唯独结算可以把余额扣成深度负数 ——
// 一旦被伪造的大电量利用，用户余额变负后连正常退款都会被拒，资金被套牢。
// 这里给结算也设一个透支上限，超限则不写负余额，订单保持待结算等人工处理。
const settleOverdraftLimitCents = 20000

type chargeReq struct {
	StationID int64 `json:"stationId"`
	GunID     int64 `json:"gunId"`
	UserID    int64 `json:"userId"`
}

func (a *App) targetTenantUser(r *http.Request, userID int64) (int64, error) {
	s := current(r)
	if s.Role == "user" {
		return s.TenantUserID, nil
	}
	if userID <= 0 {
		return 0, fail(400, "请指定用户")
	}
	return a.tenantUserID(s.TenantID, userID)
}

func (a *App) gunBusy(gunID, excludeReservation int64) bool {
	var n int
	_ = a.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM reservations WHERE gun_id=? AND status IN ('pending','active') AND id<>?)
		+ (SELECT COUNT(*) FROM orders WHERE gun_id=? AND status='charging')`, gunID, excludeReservation, gunID).Scan(&n)
	return n > 0
}

func (a *App) createReservation(w http.ResponseWriter, r *http.Request) {
	var req chargeReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	// 租户停用后不得开充：运营的停服动作必须真的生效。
	if err := a.tenantActive(s.TenantID); err != nil {
		writeErr(w, err)
		return
	}
	tuID, err := a.targetTenantUser(r, req.UserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	st, err := a.getStation(req.StationID, s.TenantID)
	if err != nil || st.Status != "active" {
		writeErr(w, fail(404, "场站不存在或已停用"))
		return
	}
	g, err := a.getGun(req.GunID, s.TenantID)
	if err != nil || g.StationID != st.ID {
		writeErr(w, fail(404, "充电枪不存在"))
		return
	}
	if !g.PileEnabled {
		writeErr(w, fail(409, "该充电桩已停用，无法预约"))
		return
	}
	// 故障/检修中的桩不接受新预约：预约到点会自动启动充电并预扣，
	// 约到一台坏桩上等于让用户白等一晚。
	if reason := pileUnavailableReason(g.PileMaintenance); reason != "" {
		writeErr(w, fail(409, reason))
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.gunBusy(g.ID, 0) {
		writeErr(w, fail(409, "该充电枪已被预约或正在充电"))
		return
	}
	// 预约也要看可用余额：预约到点会自动启动充电并预扣，
	// 此刻冻结中的钱不能被重复承诺。
	wb, err := a.walletBalanceOf(s.TenantID, tuID)
	if err != nil {
		writeErr(w, fail(404, "钱包不存在"))
		return
	}
	need := st.StartThresholdCents + preAuthAmount(st)
	if wb.Available < need {
		writeErr(w, fail(409, "可用余额不足，启动需至少 "+moneyText(need)))
		return
	}
	startAt := nextStartTime(st.DefaultStartTime)
	res, err := a.DB.Exec(`INSERT INTO reservations(tenant_id,station_id,gun_id,tenant_user_id,start_at,status,created_at)
		VALUES(?,?,?,?,?,?,?)`, s.TenantID, st.ID, g.ID, tuID, startAt.Format(time.RFC3339), "pending", now())
	if err != nil {
		writeErr(w, err)
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "startAt": startAt.Format(time.RFC3339), "status": "pending"})
	a.enqueueNotify(s.TenantID, a.userIDOfTenantUser(tuID), "reserved", "预约成功",
		"已预约场站「"+st.Name+"」，预计启动时间 "+startAt.Format("2006-01-02 15:04")+"。用户不可修改启动时间，当天过点自动顺延次日。", g.ID)
}

func (a *App) userIDOfTenantUser(tuID int64) int64 {
	var uid int64
	_ = a.DB.QueryRow(`SELECT user_id FROM tenant_users WHERE id=?`, tuID).Scan(&uid)
	return uid
}

func (a *App) listReservations(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	userID, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT rs.id,rs.gun_id,rs.start_at,rs.status,st.name,u.phone,u.name,u.id,rs.created_at,COALESCE(g.gun_code,'')
		FROM reservations rs JOIN stations st ON st.id=rs.station_id
		JOIN tenant_users tu ON tu.id=rs.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN guns g ON g.id=rs.gun_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND rs.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		query += ` AND rs.tenant_user_id=?`
		args = append(args, s.TenantUserID)
	} else if userID > 0 {
		query += ` AND u.id=?`
		args = append(args, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	query += ` ORDER BY rs.id DESC LIMIT 300`
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, gunID, userID int64
		var startAt, status, stationName, phone, name, created, gunCode string
		if err = rows.Scan(&id, &gunID, &startAt, &status, &stationName, &phone, &name, &userID, &created, &gunCode); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "gunId": gunID, "gunCode": gunCode, "startAt": startAt, "startTime": startAt, "status": status,
			"stationName": stationName, "phone": phone, "name": name, "userId": userID, "createdAt": created})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) cancelReservation(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	var tuID, uid, gunID int64
	var stName, startAt string
	// 超管可见全部租户；其余角色锁定本租户。
	// 早期一律按 tenant_id = s.TenantID 过滤，超管 TenantID 恒为 0 → 永远 404。
	resQuery := `SELECT rs.tenant_user_id,st.name,u.id,rs.start_at,rs.gun_id FROM reservations rs
		JOIN stations st ON st.id=rs.station_id JOIN tenant_users tu ON tu.id=rs.tenant_user_id JOIN users u ON u.id=tu.user_id
		WHERE rs.id=?`
	resArgs := []any{id}
	if s.Role != "super" {
		resQuery += ` AND rs.tenant_id=?`
		resArgs = append(resArgs, s.TenantID)
	}
	err = a.DB.QueryRow(resQuery, resArgs...).Scan(&tuID, &stName, &uid, &startAt, &gunID)
	if err != nil {
		writeErr(w, fail(404, "预约不存在"))
		return
	}
	statusText := ""
	_ = a.DB.QueryRow(`SELECT status FROM reservations WHERE id=?`, id).Scan(&statusText)
	if s.Role == "user" && tuID != s.TenantUserID {
		writeErr(w, fail(403, "不能取消他人的预约"))
		return
	}
	if statusText != "pending" {
		writeErr(w, fail(409, "预约已启动或已关闭，不能取消"))
		return
	}
	_, err = a.DB.Exec(`UPDATE reservations SET status='cancelled',closed_at=? WHERE id=?`, now(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, true)
	a.enqueueNotify(s.TenantID, uid, "reservation_cancelled", "预约已取消", "场站「"+stName+"」的预约已取消，原启动时间 "+startAt+"。", gunID)
}

func (a *App) startCharge(w http.ResponseWriter, r *http.Request) {
	var req chargeReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	// 租户停用后不得开充。
	if err := a.tenantActive(s.TenantID); err != nil {
		writeErr(w, err)
		return
	}
	tuID, err := a.targetTenantUser(r, req.UserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	g, err := a.getGun(req.GunID, s.TenantID)
	if err != nil {
		writeErr(w, fail(404, "充电枪不存在"))
		return
	}
	if !g.PileEnabled {
		writeErr(w, fail(409, "该充电桩已停用，无法启动充电"))
		return
	}
	// 人工标记为故障/检修中的桩一律不接受新的充电启动。
	// 设备在线不代表桩能用：枪线接、计费板故障这类问题设备侧完全看不出来，
	// 只有现场知道。让用户在故障桩上扫码充电，产生的必然是一笔要退款的订单。
	if reason := pileUnavailableReason(g.PileMaintenance); reason != "" {
		writeErr(w, fail(409, reason))
		return
	}
	// 离线桩不得启动：0x34 启机指令会先落库等桩上线后补发，
	// 桩若几小时后才恢复联网，就会在用户早已离开的车位上凭空开充并扣费。
	// 即使指令带有效期兜底，也不该让用户面对一个「可能几小时后才生效」的启动。
	if g.PileStatus != "online" {
		writeErr(w, fail(409, "充电桩当前不在线，无法启动充电，请稍后再试或联系场站管理员"))
		return
	}
	st, err := a.getStation(g.StationID, s.TenantID)
	if err != nil {
		writeErr(w, fail(404, "场站不存在"))
		return
	}
	if st.Status != "active" {
		writeErr(w, fail(409, "场站已停用，无法启动充电"))
		return
	}
	a.mu.Lock()
	// 指令下发必须发生在解锁之后（SendCommand 内含 TCP 写，桩端不读会卡 10 秒）。
	// 用 defer 保证所有 return 分支都能正确解锁并补发指令。
	var pending *pendingSend
	defer func() {
		a.mu.Unlock()
		a.sendPending(pending)
	}()
	if a.gunBusy(g.ID, 0) {
		writeErr(w, fail(409, "该充电枪已被预约或正在充电"))
		return
	}
	// 余额判定必须看「可用余额」= 账面余额 - 已冻结。
	// 冻结中的钱已经被别的订单预扣走了，不能再用来启动新订单。
	wb, err := a.walletBalanceOf(s.TenantID, tuID)
	if err != nil {
		writeErr(w, fail(404, "钱包不存在"))
		return
	}
	preAuth := preAuthAmount(st)
	need := st.StartThresholdCents + preAuth
	if wb.Available < need {
		writeErr(w, fail(409, "可用余额需不少于 "+moneyText(need)+" 才能启动"))
		return
	}
	// 预扣 + 建订单在同一事务里：冻结成功但订单没建成会留下解冻不掉的冻结额。
	orderID, err := a.freezeAndCreateOrder(s.TenantID, st.ID, g.ID, tuID, 0, preAuth)
	if err != nil {
		writeErr(w, fail(409, err.Error()))
		return
	}
	_, _ = a.DB.Exec(`UPDATE guns SET status='charging' WHERE id=?`, g.ID)
	pending = &pendingSend{deviceNo: g.DeviceNo, gunCode: g.GunCode, command: "START",
		payload: strconv.FormatInt(orderID, 10)}
	writeJSON(w, http.StatusOK, map[string]any{"id": orderID, "orderId": orderID, "status": "charging"})
	a.enqueueNotify(s.TenantID, a.userIDOfTenantUser(tuID), "charge_started", "充电已启动", "场站「"+st.Name+"」充电已启动，订单号 "+strconv.FormatInt(orderID, 10)+"。", g.ID)
}

func (a *App) stopCharge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		GunID int64 `json:"gunId"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	// 超管可见全部租户的枪；其余角色锁定本租户。
	// 早期一律按 tenant_id = s.TenantID 过滤，超管 TenantID 恒为 0 → 永远 404，
	// 而超管正是现场需要强制停止充电的兜底角色。
	g, err := a.getGunForScope(req.GunID, s)
	if err != nil {
		writeErr(w, fail(404, "充电枪不存在"))
		return
	}
	a.mu.Lock()
	// 停机指令同样挪到解锁后下发（SendCommand 内含 TCP 写，最长 10 秒）。
	var pending *pendingSend
	defer func() {
		a.mu.Unlock()
		a.sendPending(pending)
	}()
	var orderID, tuID, orderTenant int64
	err = a.DB.QueryRow(`SELECT id,tenant_user_id,tenant_id FROM orders WHERE gun_id=? AND status='charging' ORDER BY id DESC LIMIT 1`, g.ID).
		Scan(&orderID, &tuID, &orderTenant)
	if err != nil {
		writeErr(w, fail(404, "没有正在充电的订单"))
		return
	}
	if s.Role == "user" && tuID != s.TenantUserID {
		writeErr(w, fail(403, "不能停止他人的充电"))
		return
	}
	pending = &pendingSend{deviceNo: g.DeviceNo, gunCode: g.GunCode, command: "STOP",
		payload: strconv.FormatInt(orderID, 10)}
	_, _ = a.DB.Exec(`UPDATE orders SET status='pending_settle',end_at=? WHERE id=?`, now(), orderID)
	a.releaseGun(g.ID)
	// 通知发给订单所属租户（超管代为停止时 s.TenantID 恒为 0，发给租户 0 等于没发）。
	a.enqueueNotify(orderTenant, a.userIDOfTenantUser(tuID), "charge_stopped", "充电已停止",
		"订单 "+strconv.FormatInt(orderID, 10)+" 已停止充电，待结算。", g.ID)
	writeJSON(w, http.StatusOK, true)
}

// releaseGun 释放一把枪：枪置为空闲，并关闭该枪上仍挂着的活跃预约。
//
// 所有「充电结束」的路径都必须走这里。此前各路径各写各的 SQL，
// 结果出现两类状态不一致：
//   - 0x3B（桩端上报结束）只改了订单，枪一直停在「充电中」，
//     而 gunBusy 是按「该枪有 charging 订单」判忙的 —— 订单已结束、
//     枪却永远显示占用，这把枪再也预约不了、也启动不了；
//   - 桩离线巡检把枪置为空闲，却没关预约单，预约与枪状态对不上。
func (a *App) releaseGun(gunID int64) {
	if gunID <= 0 {
		return
	}
	_, _ = a.DB.Exec(`UPDATE guns SET status='idle' WHERE id=?`, gunID)
	_, _ = a.DB.Exec(`UPDATE reservations SET status='completed',closed_at=? WHERE gun_id=? AND status='active'`, now(), gunID)
}

func (a *App) insertOrder(tenantID, stationID, gunID, tuID, reservationID int64) (int64, error) {
	res, err := a.DB.Exec(`INSERT INTO orders(tenant_id,station_id,gun_id,tenant_user_id,reservation_id,status,start_at,created_at)
		VALUES(?,?,?,?,?,?,?,?)`, tenantID, stationID, gunID, tuID, reservationID, "charging", now(), now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (a *App) listOrders(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	userID, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT o.id,o.status,o.start_at,o.end_at,o.settle_at,o.energy_wh,o.amount_cents,o.energy_fee_cents,o.service_fee_cents,o.tariff_detail,
		COALESCE(o.trade_no,''),st.name,u.phone,u.name,u.id,COALESCE(g.gun_code,''),o.gun_id,o.station_id,
		COALESCE(o.realtime_paid_cents,0),COALESCE(o.live_amount_cents,0)
		FROM orders o JOIN stations st ON st.id=o.station_id JOIN tenant_users tu ON tu.id=o.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN guns g ON g.id=o.gun_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND o.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		query += ` AND o.tenant_user_id=?`
		args = append(args, s.TenantUserID)
	} else if userID > 0 {
		query += ` AND u.id=?`
		args = append(args, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	// 分页：总数与当页数据分别查询，WHERE 条件保持一致。
	countQuery := `SELECT COUNT(*)
		FROM orders o JOIN stations st ON st.id=o.station_id JOIN tenant_users tu ON tu.id=o.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN guns g ON g.id=o.gun_id WHERE 1=1`
	countArgs := []any{}
	if s.Role != "super" {
		countQuery += ` AND o.tenant_id=?`
		countArgs = append(countArgs, s.TenantID)
	}
	if s.Role == "user" {
		countQuery += ` AND o.tenant_user_id=?`
		countArgs = append(countArgs, s.TenantUserID)
	} else if userID > 0 {
		countQuery += ` AND u.id=?`
		countArgs = append(countArgs, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		countQuery += clause
		countArgs = append(countArgs, kargs...)
	}
	total := countRows(a.DB, countQuery, countArgs...)

	limit, offset := pageParams(r, 200, 1000)
	query += ` ORDER BY o.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, userID, gunID, stationID int64
		var status, startAt, endAt, settleAt, stationName, phone, name, gunCode, tradeNo string
		var energyWh, amount, energyFee, serviceFee, realtimePaid, liveAmount int64
		var tariffDetail string
		if err = rows.Scan(&id, &status, &startAt, &endAt, &settleAt, &energyWh, &amount, &energyFee, &serviceFee, &tariffDetail,
			&tradeNo, &stationName, &phone, &name, &userID, &gunCode, &gunID, &stationID, &realtimePaid, &liveAmount); err != nil {
			writeErr(w, err)
			return
		}
		var detail any
		meteredWh, billedWh, lossPct := energyWh, energyWh, float64(0)
		if tariffDetail != "" {
			if e := json.Unmarshal([]byte(tariffDetail), &detail); e == nil {
				if m, ok := detail.(map[string]any); ok {
					if v, ok := m["meteredEnergyWh"].(float64); ok && v > 0 {
						meteredWh = int64(v)
					}
					if v, ok := m["billedEnergyWh"].(float64); ok && v > 0 {
						billedWh = int64(v)
					}
					if v, ok := m["lossPercent"].(float64); ok {
						lossPct = v
					}
				}
			}
		}
		out = append(out, map[string]any{"id": id, "status": status, "startAt": startAt, "endAt": endAt,
			"startTime": startAt, "endTime": endAt, "settleAt": settleAt, "energyWh": energyWh,
			"meteredEnergyWh": meteredWh, "billedEnergyWh": billedWh, "lossPercent": lossPct,
			"amountCents": amount, "energyFeeCents": energyFee, "serviceFeeCents": serviceFee, "tariffDetail": detail,
			// 实时扣减相关：
			//   liveAmountCents     —— 充电中按当前电量算出的实时预估账单；
			//                         订单结算后等于最终账单金额。
			//   realtimePaidCents  —— 本单累计已从钱包扣走的金额。
			// 用户端「充电中已花费多少」读 liveAmountCents。
			"liveAmountCents": liveAmount, "realtimePaidCents": realtimePaid,
			"tradeNo": tradeNo, "stationName": stationName, "phone": phone, "name": name, "userId": userID,
			// gunId / stationId 是 H5「停止充电」按钮的匹配依据：
			// ChargeView.vue 用 charging.find(item => item.gunId === selectedGunId)
			// 定位当前订单，取不到 gunId 就永远找不到订单，按钮恒为禁用。
			"gunId": gunID, "stationId": stationID, "gunCode": gunCode})
	}
	writePaged(w, total, limit, offset, out)
}

// myChargingOrders 返回当前用户正在充电的订单（含实时金额与钱包余额）。
//
// 为什么单独开一个接口：H5 充电页要每几秒轮询一次「已经花了多少钱」，
// 而 /my/orders 是全量订单列表（含全部历史订单），轮询它既费流量也费数据库。
// 这里只取 charging 状态的订单，一次查询搞定，顺带把钱包余额带回去
// （用户在充电页最关心的就是「我兜里还剩多少钱」）。
func (a *App) myChargingOrders(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	rows, err := a.DB.Query(`SELECT o.id,o.gun_id,o.station_id,o.status,o.start_at,o.energy_wh,o.amount_cents,
		COALESCE(o.realtime_paid_cents,0),COALESCE(o.live_amount_cents,0),st.name,COALESCE(g.gun_code,'')
		FROM orders o JOIN stations st ON st.id=o.station_id LEFT JOIN guns g ON g.id=o.gun_id
		WHERE o.tenant_id=? AND o.tenant_user_id=? AND o.status='charging'
		ORDER BY o.id DESC LIMIT 20`, s.TenantID, s.TenantUserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, gunID, stationID, energyWh, amount, paid, live int64
		var status, startAt, stationName, gunCode string
		if err = rows.Scan(&id, &gunID, &stationID, &status, &startAt, &energyWh, &amount,
			&paid, &live, &stationName, &gunCode); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "gunId": gunID, "stationId": stationID, "gunCode": gunCode, "stationName": stationName,
			"status": status, "startAt": startAt, "startTime": startAt, "energyWh": energyWh,
			"amountCents": amount, "liveAmountCents": live, "realtimePaidCents": paid,
		})
	}
	// 显式关闭结果集再查钱包：连接池只有 1 个连接，
	// 结果集没关干净时再发查询会互相等待（死锁）。
	rows.Close()
	// 余额放在最后查：连接池只有 1 个连接，不能在 rows.Next() 循环里嵌套查询。
	balance, frozen := int64(0), int64(0)
	if wb, werr := a.walletBalanceOf(s.TenantID, s.TenantUserID); werr == nil {
		balance, frozen = wb.Balance, wb.Frozen
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"orders": out, "balanceCents": balance, "frozenCents": frozen, "availableCents": balance - frozen,
	})
}

func (a *App) manualSettle(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	// 租户作用域：普通角色锁定本租户；超管可见全部租户。
	//
	// 早期实现一律按 tenant_id = s.TenantID 过滤，而超管的 TenantID 恒为 0，
	// 于是超管点「手动结算」永远查不到订单（恒 404）——
	// 而超管恰恰是现场结算异常时最需要手动兜底的人。
	query := `SELECT status FROM orders WHERE id=?`
	args := []any{id}
	if s.Role != "super" {
		query += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	var status string
	if err = a.DB.QueryRow(query, args...).Scan(&status); err != nil {
		writeErr(w, fail(404, "订单不存在"))
		return
	}
	if status != "pending_settle" {
		writeErr(w, fail(409, "订单不在待结算状态"))
		return
	}
	a.mu.Lock()
	err = a.settleOrder(id)
	a.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	// 人工结算单独留痕：settleOrder 记的是系统结算事件，
	// 这里补记「谁手动触发的」，两者共同构成完整审计链。
	a.auditRequest(r, auditSettle, "order:"+strconv.FormatInt(id, 10), "manual=true")
	writeJSON(w, http.StatusOK, true)
}

// settleOrder 结算一笔订单：按分时快照计算电费与服务费，从钱包扣款并记账。
//
// 资金安全要点：
//  1. 结算允许把余额扣成负数（业务决策：透支超限不再挂起等人工，自动结算）。
//     启动门槛（可用余额 ≥ 启动金额 + 预扣）与断电阈值仍在充电前/中生效，
//     这里放开的是「结算」这一环：账单已确定，欠款记账、后续充值自动冲抵。
//     充值/用户主动退款路径仍要求 after >= 0，不受影响。
//  2. 余额变更与流水写入必须在同一事务内，否则中途崩溃会出现「账实不符」。
//  3. 幂等：同一订单只能产生一笔消费流水（biz_no 唯一）。
//  4. 实时扣减对账：充电过程中钱包已按电量实时扣过钱（orders.realtime_paid_cents），
//     这里只结算「最终账单 - 已扣额」的差额，避免二次扣款。
//     差额可以为负（封顶价/免单规则让最终账单低于已扣额），
//     此时把多收的钱退回给用户，流水金额为正、余额相应增加。
func (a *App) settleOrder(orderID int64) error {
	var tenantID, tuID, stationID, energyWh, gunID int64
	var snapshotRaw string
	var stationOverdraft int64
	var startAt, endAt string
	var paidRealtime int64
	// 费率取订单的快照（建单瞬间冻结），而不是场站当前值：
	// 充电期间改价会追溯影响进行中的订单。
	//
	// 老订单没有快照（空串），回退到场站当前费率，保持向后兼容。
	err := a.DB.QueryRow(`SELECT o.tenant_id,o.tenant_user_id,o.station_id,o.energy_wh,o.gun_id,
		o.tariff_snapshot,COALESCE(s.max_overdraft_cents,0),o.start_at,o.end_at,o.realtime_paid_cents
		FROM orders o LEFT JOIN stations s ON s.id=o.station_id WHERE o.id=?`, orderID).
		Scan(&tenantID, &tuID, &stationID, &energyWh, &gunID, &snapshotRaw, &stationOverdraft, &startAt, &endAt, &paidRealtime)
	if err != nil {
		return err
	}
	snap, hasSnap := parseSnapshot(snapshotRaw)
	if !hasSnap {
		snap, err = loadStationTariff(a.DB, stationID)
		if err != nil {
			return err
		}
	}
	// 已被他人结算过就直接返回，避免重复扣款。
	var settledStatus string
	_ = a.DB.QueryRow(`SELECT status FROM orders WHERE id=?`, orderID).Scan(&settledStatus)
	if settledStatus == "settled" {
		return nil
	}

	bd, err := calcCharge(a.DB, orderID, energyWh, snap)
	if err != nil {
		return err
	}
	// 场站级计费规则（免单时长 / 起步价 / 封顶价）。
	//
	// 规则同样取自快照：运营在充电期间调免单时长或封顶价，
	// 不应追溯影响已经开始的订单（与电价快照同一条铁律）。
	// 时长取 end_at - start_at；异常路径下 end_at 为空 → 时长未知（0），
	// 此时免单时长无法折算，其余规则（起步/封顶）照常生效。
	applyFeeRules(&bd, feeRulesFromSnapshot(snap), orderDurationMinutes(startAt, endAt))
	amount := bd.EnergyFeeCents + bd.ServiceFeeCents
	detail := detailJSON(bd)

	// 实时扣减对账。
	//
	// 充电过程中钱包已按电量实时扣过钱（paidRealtime），
	// 这里只结算「最终账单 - 已扣额」的差额，绝不二次扣款。
	//
	// 差额为负说明**多收了**：封顶价把电费压到上限、或免单时长让最终账单
	// 低于已扣额时就会发生。此时把多收的钱退回给用户，
	// 流水金额为正、余额相应增加 —— 账实一致不变量（余额 = Σ流水）依然成立。
	delta := amount - paidRealtime

	wb, err := a.walletBalanceOf(tenantID, tuID)
	if err != nil {
		return err
	}
	wid := wb.WalletID
	balance := wb.Balance
	// 结算允许写负余额：不再因透支超限挂起订单等人工。
	// 启动门槛与断电阈值照旧在充电前/中拦截，这里只让「已确定账单」落到账上，
	// 欠款形成负余额，用户后续充值会先冲抵欠款（余额从负数往上加）。
	// stationOverdraft / wb.overdraftLimit 仍保留字段以兼容存量配置，但结算不再据此拒绝。
	_ = stationOverdraft
	after := balance - delta
	// 结算幂等单号。服务端生成，客户端无法占用这个命名空间
	// （充值/退款的客户端单号会被加上「类型:租户ID:」前缀，见 normalizeBizNo）。
	bizNo := "CS" + strconv.FormatInt(orderID, 10)

	tx, err := a.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// 幂等判定：必须是「本订单的消费流水」才算此前已扣款。
	//
	// 早期实现只比对 (tenant_id, biz_no)，不校验 kind / wallet_id / tenant_user_id，
	// 于是客户端可以先发一笔 1 分钱的充值把「CS+订单号」这个完全可预测的单号占住，
	// 后续该订单结算时命中幂等查询、整笔扣款被直接跳过 —— 用户白嫖充电，
	// 订单显示已结算、余额却分毫未动，账实不符且审计链断裂。
	var lID, lWallet, lTU int64
	var lKind string
	err = tx.QueryRow(`SELECT id,wallet_id,tenant_user_id,kind FROM wallet_ledgers
		WHERE tenant_id=? AND biz_no=?`, tenantID, bizNo).Scan(&lID, &lWallet, &lTU, &lKind)
	if err == nil {
		if lKind != "consume" || lWallet != wid || lTU != tuID {
			return fmt.Errorf("幂等单号 %s 已被非本订单的消费流水占用(kind=%s)，拒绝结算", bizNo, lKind)
		}
		// 确实是本订单的消费流水 → 幂等补状态，保证不重复扣款。
		// 预扣也要一并冲销：上次结算已写流水但没走完收尾（崩溃）时，
		// 冻结额会一直占着用户的可用余额。
		if err = a.settlePreAuthInTx(tx, orderID, wid); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE orders SET status='settled',amount_cents=?,energy_fee_cents=?,service_fee_cents=?,tariff_detail=?,settle_at=?,
			realtime_paid_cents=?,live_amount_cents=? WHERE id=?`,
			amount, bd.EnergyFeeCents, bd.ServiceFeeCents, detail, now(),
			amount, amount, orderID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != sql.ErrNoRows {
		return err
	}
	// 冲销预扣：先把启动时冻结的那笔钱解冻，再按实际消费扣款。
	// 两者同一事务，避免出现「钱已扣但还冻着」或「已解冻但没扣款」。
	if err = a.settlePreAuthInTx(tx, orderID, wid); err != nil {
		return err
	}
	// 结算流水只写**差额**：金额为负表示补扣，为正表示退回多收的钱。
	// 这样「实时流水之和 + 结算流水 = 最终账单」恒成立，
	// 账实一致不变量（钱包余额 = Σ流水金额）不受影响。
	settleRemark := "充电结算(电费" + moneyText(bd.EnergyFeeCents) + " 服务费" + moneyText(bd.ServiceFeeCents) + ")"
	if paidRealtime > 0 {
		if delta < 0 {
			settleRemark += "，实时已扣 " + moneyText(paidRealtime) + "，按封顶/免单规则退回 " + moneyText(-delta)
		} else {
			settleRemark += "，实时已扣 " + moneyText(paidRealtime) + "，本次补扣 " + moneyText(delta)
		}
	}
	if _, err = tx.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, tenantID, wid, tuID, "consume", -delta, after, "system", "", settleRemark, 0, bizNo, now()); err != nil {
		return err
	}
	// 余额用原子增量更新，避免并发下的读-改-写丢更新。
	// 结算允许负余额，所以这里不设余额下限守卫（启动/退款路径仍各自守卫）。
	// delta 为负时这条语句等价于「加钱」（退回多收）。
	res, err := tx.Exec(`UPDATE wallets SET balance_cents=balance_cents-?,updated_at=?
		WHERE id=?`, delta, now(), wid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("结算失败：钱包余额已被并发修改，请重试")
	}
	if _, err = tx.Exec(`UPDATE orders SET status='settled',amount_cents=?,energy_fee_cents=?,service_fee_cents=?,tariff_detail=?,settle_at=?,
		realtime_paid_cents=?,live_amount_cents=? WHERE id=?`,
		amount, bd.EnergyFeeCents, bd.ServiceFeeCents, detail, now(),
		amount, amount, orderID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}

	usage := "用电 " + strconv.FormatFloat(float64(energyWh)/1000, 'f', 2, 64) + " 度"
	if bd.LossEnergyWh > 0 {
		usage += "（计费 " + strconv.FormatFloat(float64(bd.BilledEnergyWh)/1000, 'f', 2, 64) +
			" 度，损耗 " + strconv.FormatFloat(bd.LossPercent, 'f', 1, 64) + "%）"
	}
	a.enqueueNotify(tenantID, a.userIDOfTenantUser(tuID), "settled", "充电已结算",
		"订单 "+strconv.FormatInt(orderID, 10)+" 已结算，"+usage+
			"，电费 "+moneyText(bd.EnergyFeeCents)+"、服务费 "+moneyText(bd.ServiceFeeCents)+
			"，合计 "+moneyText(amount)+"，余额 "+moneyText(after)+"。", gunID)
	a.logf("settle order=%d tenant=%d user=%d energyWh=%d amount=%d paidRealtime=%d delta=%d balance=%d->%d",
		orderID, tenantID, tuID, energyWh, amount, paidRealtime, delta, balance, after)
	// 结算是资金变动事件，必须进审计表。调度器/看门狗触发时没有 HTTP 请求，
	// 直接用 writeAudit 记系统操作者（operator=0），人工结算的审计在 manualSettle 单独记。
	//
	// 结算允许负余额后，审计必须**显式标记**欠款场景：
	// 只记 amount/delta 的话，运营在审计表里看不出哪几单产生了坏账，
	// 只能逐笔去查流水。这里把 NEGATIVE_BALANCE / debtCents 写进 detail，
	// 审计列表按 action=order_settle 过滤后即可一眼识别。
	auditDetail := "amount=" + strconv.FormatInt(amount, 10) +
		" energyWh=" + strconv.FormatInt(energyWh, 10) +
		" paidRealtime=" + strconv.FormatInt(paidRealtime, 10) +
		" delta=" + strconv.FormatInt(delta, 10) +
		" balanceAfter=" + strconv.FormatInt(after, 10)
	if after < 0 {
		auditDetail += " NEGATIVE_BALANCE=true debtCents=" + strconv.FormatInt(-after, 10)
	} else {
		auditDetail += " NEGATIVE_BALANCE=false"
	}
	a.writeAudit(auditEntry{TenantID: tenantID, Operator: 0, Role: "system",
		Action: auditSettle, Target: "order:" + strconv.FormatInt(orderID, 10),
		Detail: auditDetail})
	return nil
}

func (a *App) RunScheduler(stop <-chan struct{}) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	// 数据清理每天跑一次（审计日志保留 180 天）。
	//
	// 为什么不在每轮 10 秒的 tick 里做：DELETE 是全表扫描 + 写放大，
	// 每 10 秒跑一次纯属浪费 IO；而每天一次足以把审计表控制在合理规模。
	cleanupTicker := time.NewTicker(24 * time.Hour)
	defer cleanupTicker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			a.schedulerTick()
		case <-cleanupTicker.C:
			a.cleanupAuditLogs()
		}
	}
}

func (a *App) schedulerTick() {
	a.mu.Lock()
	// 设备指令下发统一挪到解锁之后：SendCommand 内含 TCP 写（最长 10 秒超时），
	// 在锁内调用会让一台不在线的桩把所有写操作堵住。
	// 这里先收集本轮要下发的指令，函数返回前再统一发出。
	var deviceSends []*pendingSend
	defer func() {
		a.mu.Unlock()
		for _, p := range deviceSends {
			a.sendPending(p)
		}
	}()

	a.markOfflinePiles()

	rows, err := a.DB.Query(`SELECT id,tenant_id,station_id,gun_id,tenant_user_id FROM reservations WHERE status='pending' AND start_at<=? LIMIT 50`, now())
	if err != nil {
		return
	}
	type due struct{ id, tid, sid, gid, tu int64 }
	var dues []due
	for rows.Next() {
		var d due
		if rows.Scan(&d.id, &d.tid, &d.sid, &d.gid, &d.tu) == nil {
			dues = append(dues, d)
		}
	}
	rows.Close()
	for _, d := range dues {
		st, err := a.getStation(d.sid, d.tid)
		if err != nil {
			a.closeReservation(d.id, "failed")
			continue
		}
		// 场站已被停用：预约无法自动启动，取消并通知用户。
		if st.Status != "active" {
			a.closeReservation(d.id, "failed")
			a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
				"该场站已停用，预约已取消，请重新选择其他场站。", d.gid)
			continue
		}
		if a.gunBusy(d.gid, d.id) {
			// 到点枪被占用：按「当天过点自动顺延次日」约定重排，而非直接作废。
			// 最多顺延 7 次，避免长期占用导致无限循环；超限才失败并通知。
			var count int
			_ = a.DB.QueryRow(`SELECT postpone_count FROM reservations WHERE id=?`, d.id).Scan(&count)
			if count >= 7 {
				a.closeReservation(d.id, "failed")
				a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
					"预约枪位连续多日被占用，已自动取消，请重新预约。", d.gid)
				continue
			}
			next := nextStartTime(st.DefaultStartTime)
			_, _ = a.DB.Exec(`UPDATE reservations SET start_at=?,postpone_count=postpone_count+1 WHERE id=?`, clock.Format2(next), d.id)
			continue
		}
		// 余额判定按可用余额（账面余额 - 已冻结），
		// 冻结中的钱已被别的订单预扣走，不能重复承诺。
		wb, err := a.walletBalanceOf(d.tid, d.tu)
		preAuth := preAuthAmount(st)
		if err != nil || wb.Available < st.StartThresholdCents+preAuth {
			a.closeReservation(d.id, "failed")
			a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
				"余额不足或钱包异常，预约已取消，请充值后重新预约。", d.gid)
			continue
		}
		var gun gunInfo
		if err = a.DB.QueryRow(`SELECT g.id,g.tenant_id,g.gun_no,g.gun_code,g.status,p.device_no,p.station_id,p.enabled,p.status,p.maintenance_status FROM guns g
			JOIN piles p ON p.id=g.pile_id WHERE g.id=?`, d.gid).Scan(&gun.ID, &gun.TenantID, &gun.GunNo, &gun.GunCode, &gun.Status, &gun.DeviceNo, &gun.StationID, &gun.PileEnabled, &gun.PileStatus, &gun.PileMaintenance); err != nil {
			a.closeReservation(d.id, "failed")
			continue
		}
		// 桩已被运营停用：预约无法自动启动，直接取消并告知用户，
		// 否则停用后到点仍会自动开充，与运营意图相悖。
		if !gun.PileEnabled {
			a.closeReservation(d.id, "failed")
			a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
				"该充电桩已停用，预约已取消，请重新选择其他场站。", d.gid)
			continue
		}
		// 桩被标记为故障/检修：预约自动启动同样要拦，
		// 否则用户在坏桩上「预约成功」却自动开充出一笔要退款的订单。
		if reason := pileUnavailableReason(gun.PileMaintenance); reason != "" {
			a.closeReservation(d.id, "failed")
			a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
				reason+"，预约已取消，请重新选择其他场站。", d.gid)
			continue
		}
		// 桩当前离线：启机指令会等桩上线后补发，用户多半已经离开车位。
		// 与手动启动保持一致：直接取消预约并告知。
		if gun.PileStatus != "online" {
			a.closeReservation(d.id, "failed")
			a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
				"充电桩当前不在线，预约已取消，请稍后重新预约。", d.gid)
			continue
		}
		orderID, err := a.freezeAndCreateOrder(d.tid, d.sid, d.gid, d.tu, d.id, preAuth)
		if err != nil {
			// 预扣失败（可用余额被并发占用）→ 预约失败并通知。
			a.closeReservation(d.id, "failed")
			a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "reservation_failed", "预约启动失败",
				"可用余额不足或钱包异常，预约已取消，请充值后重新预约。", d.gid)
			continue
		}
		_, _ = a.DB.Exec(`UPDATE reservations SET status='active',started_at=? WHERE id=?`, now(), d.id)
		_, _ = a.DB.Exec(`UPDATE guns SET status='charging' WHERE id=?`, d.gid)
		deviceSends = append(deviceSends, &pendingSend{deviceNo: gun.DeviceNo, gunCode: gun.GunCode,
			command: "START", payload: strconv.FormatInt(orderID, 10)})
		a.enqueueNotify(d.tid, a.userIDOfTenantUser(d.tu), "charge_started", "预约充电已启动",
			"场站「"+st.Name+"」预约充电已启动，订单号 "+strconv.FormatInt(orderID, 10)+"。", d.gid)
	}

	// 掉线看门狗：把「卡在 charging」的订单收口。
	a.reapStaleChargingOrders()

	// 启机失败收口：桩回 0x33 失败后订单置 stopped，
	// 但 stopped 既不在结算范围也不在实时扣费范围，必须单独冲销
	// 预扣冻结额与已实时扣走的钱，并关闭仍 active 的预约单。
	a.reapFailedStartOrders()

	// 充电实时扣费：钱包余额随电量实时下降（用户端也能实时看到已花费金额）。
	//
	// 顺序很关键：必须排在断电/预警阈值检查**之前**。
	// 阈值判定看的是「可用余额」，先扣费再判阈值，余额真的掉到阈值以下时
	// 才能在同一轮里立刻断电 —— 否则阈值判定用的是还没扣这笔钱的旧余额，
	// 断电会晚一轮（10 秒），多单并发时更明显。
	a.realtimeChargePass()

	rows, err = a.DB.Query(`SELECT o.id,o.tenant_id,o.gun_id,o.tenant_user_id,s.stop_threshold_cents,s.warn_threshold_cents
		FROM orders o JOIN stations s ON s.id=o.station_id WHERE o.status='charging'`)
	if err != nil {
		return
	}
	type live struct {
		id, tid, gid, tu, stop, warn int64
	}
	var lives []live
	for rows.Next() {
		var v live
		if rows.Scan(&v.id, &v.tid, &v.gid, &v.tu, &v.stop, &v.warn) == nil {
			lives = append(lives, v)
		}
	}
	rows.Close()
	for _, v := range lives {
		// 断电/预警必须看「可用余额」（账面余额 - 已冻结）。
		// 冻结中的钱已被别的订单预扣走，继续充电等于把同一笔余额重复承诺。
		wb, err := a.walletBalanceOf(v.tid, v.tu)
		if err != nil {
			continue
		}
		// 存量脏数据兜底：写入侧的下限校验管不到升级前已落库的低阈值场站。
		// 阈值配成 0/1 分时余额会被花到见底，必须在这里按硬下限判定。
		stopThreshold := v.stop
		if stopThreshold < minStopThresholdCents {
			stopThreshold = minStopThresholdCents
		}
		if wb.Available < stopThreshold {
			if p := a.stopOrderByScheduler(v.id, v.gid, "可用余额低于断电阈值，已自动停止"); p != nil {
				deviceSends = append(deviceSends, p)
			}
			continue
		}
		if wb.Available < v.warn {
			if last, ok := a.warned[v.id]; !ok || time.Since(last) > time.Hour {
				a.warned[v.id] = time.Now()
				a.enqueueNotify(v.tid, a.userIDOfTenantUser(v.tu), "low_balance", "余额预警",
					"当前可用余额 "+moneyText(wb.Available)+"，低于预警值，请及时充值，否则将自动断电。", v.gid)
			}
		}
	}

	rows, err = a.DB.Query(`SELECT o.id,o.end_at,o.energy_final,o.settle_retry_at FROM orders o
		WHERE o.status='pending_settle'`)
	if err != nil {
		return
	}
	type pending struct {
		id        int64
		endAt     string
		energyFin int
		retryAt   string
	}
	var pendings []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.endAt, &p.energyFin, &p.retryAt) == nil {
			pendings = append(pendings, p)
		}
	}
	rows.Close()
	for _, p := range pendings {
		// 退避：结算失败（如透支超限）的订单按 settle_retry_at 等待下次重试，
		// 否则调度器每 10 秒都会失败一次并刷屏。
		if p.retryAt != "" {
			if t, err := time.Parse(time.RFC3339, p.retryAt); err == nil && time.Now().Before(t) {
				continue
			}
		}
		// 结算时机分三种：
		//
		// 1) energy_final=1：0x3B 交易记录已到达，energy_wh 是桩端权威终值。
		//    立即结算 —— 用户刚充完电，钱该立刻扣、预扣该立刻冲销。
		//
		//    早期实现不在这里结算，而是干等 settlement_timeout_hours（默认 24 小时），
		//    后果是：用户刚充完电钱不扣、预扣冻结额一直占着可用余额、
		//    而「存在未闭合订单」又挡住退款 —— 用户被整整卡住一天。
		//
		// 2) energy_final=0 且 end_at 为空：订单以异常路径转入待结算、
		//    没写结束时间。若继续等超时，这笔订单永远不会被结算、
		//    预扣的冻结额永远占着用户的可用余额。视为刚刚结束，立即结算。
		//
		// 3) energy_final=0 且 end_at 非空：用户手动停止，桩端的 0x3B 还没到，
		//    此时 energy_wh 只是最后一次遥测读数，桩端可能还在继续计量。
		//    这里给它一个「等待桩端终值」的窗口（chargeSettleWaitMinutes），
		//    窗口内等 0x3B；超时仍未到达则按最后一次遥测读数结算 ——
		//    宁可少收一点，也不能让订单永远挂着。
		if p.energyFin == 1 {
			_ = a.settleOrder(p.id)
			continue
		}
		if p.endAt == "" {
			_ = a.settleOrder(p.id)
			continue
		}
		end, err := time.Parse(time.RFC3339, p.endAt)
		if err != nil {
			continue
		}
		wait := a.settleWaitMinutes()
		if time.Since(end) >= time.Duration(wait)*time.Minute {
			_ = a.settleOrder(p.id)
		}
	}
}

// markSettleRetry 记录订单的下次结算重试时间，实现指数退避。
//
// 结算失败（如透支超限）时订单留在待结算，调度器每 10 秒跑一轮。
// 没有退避就会每 10 秒刷一次同样的错误日志，把真正的告警淹没。
//
// 退避时长按失败次数指数增长：2 → 4 → 8 → 16 → 32 分钟，封顶 30 分钟。
// 失败次数记在订单的 settle_attempts 字段上（每次失败自增 1）。
func (a *App) markSettleRetry(orderID int64) {
	var attempts int
	_ = a.DB.QueryRow(`SELECT settle_attempts FROM orders WHERE id=?`, orderID).Scan(&attempts)
	attempts++
	shift := attempts
	if shift > 5 {
		shift = 5
	}
	delay := time.Duration(1<<shift) * time.Minute // 2,4,8,16,32 分钟
	if delay > 30*time.Minute {
		delay = 30 * time.Minute
	}
	_, _ = a.DB.Exec(`UPDATE orders SET settle_attempts=?,settle_retry_at=? WHERE id=?`,
		attempts, clock.Format2(clock.Now().Add(delay)), orderID)
}

// settleWaitMinutes 返回「等待桩端终值」的窗口（分钟）。
// 窗口内订单保持待结算，等 0x3B 补报权威电量；超时则按最后一次遥测读数结算。
func (a *App) settleWaitMinutes() int {
	if a.Cfg.ChargeStaleMinutes > 0 {
		return a.Cfg.ChargeStaleMinutes
	}
	return staleChargingFallbackMinutes
}

func (a *App) closeReservation(id int64, status string) {
	_, _ = a.DB.Exec(`UPDATE reservations SET status=?,closed_at=? WHERE id=?`, status, now(), id)
}

// stopOrderByScheduler 调度器自动停止一笔订单（余额低于断电阈值等）。
// 返回待下发的停机指令，由调用方在**释放 a.mu 之后**发出。
func (a *App) stopOrderByScheduler(orderID, gunID int64, reason string) *pendingSend {
	var tuID, tid int64
	_ = a.DB.QueryRow(`SELECT tenant_user_id,tenant_id FROM orders WHERE id=?`, orderID).Scan(&tuID, &tid)
	var deviceNo, gunCode string
	_ = a.DB.QueryRow(`SELECT p.device_no,g.gun_code FROM guns g JOIN piles p ON p.id=g.pile_id WHERE g.id=?`, gunID).Scan(&deviceNo, &gunCode)
	_, _ = a.DB.Exec(`UPDATE orders SET status='pending_settle',end_at=? WHERE id=?`, now(), orderID)
	a.releaseGun(gunID)
	a.enqueueNotify(tid, a.userIDOfTenantUser(tuID), "auto_stopped", "充电已自动停止", reason+"，订单 "+strconv.FormatInt(orderID, 10)+" 待结算。", gunID)
	return &pendingSend{deviceNo: deviceNo, gunCode: gunCode, command: "STOP",
		payload: strconv.FormatInt(orderID, 10)}
}

// staleChargingFallbackMinutes 是配置缺失时的兜底看门狗时限（分钟）。
const staleChargingFallbackMinutes = 30

// reapStaleChargingOrders 收口「卡在 charging」的订单。
//
// 为什么需要：
//
// 充电订单只有在收到 0x3B（桩端上报结束）时才会离开 charging 状态。
// 但桩断网、启机指令根本没被桩接受、或者桩直接掉电时，这些 0x3B 永远不会来，
// 订单就永远停在 charging。后果是：
//   - 结算超时流程只处理 pending_settle，charging 订单永远不会结算，
//     用户的钱一直挂着；
//   - gunBusy 按「该枪有 charging 订单」判忙，这把枪被永久占用，
//     再也预约不了、也启动不了；
//   - 预扣的余额被一直冻结，用户可用余额归零。
//
// 判定依据是「最后一次活动」= max(last_report_at, start_at)：
// last_report_at 由 0x13 遥测刷新（充电中桩端每几秒上报一次），
// 所以只要还在正常充电，这个时间戳就是新的。
// 超时未刷新说明要么桩失联、要么这次充电压根没起来，两种情况都该收口。
func (a *App) reapStaleChargingOrders() {
	limitMin := a.Cfg.ChargeStaleMinutes
	if limitMin <= 0 {
		limitMin = staleChargingFallbackMinutes
	}
	cutoff := clock.Now().Add(-time.Duration(limitMin) * time.Minute)

	rows, err := a.DB.Query(`SELECT o.id,o.tenant_id,o.gun_id,o.tenant_user_id,o.start_at,o.last_report_at,o.energy_wh,
		COALESCE(p.status,''),COALESCE(p.device_no,'')
		FROM orders o JOIN guns g ON g.id=o.gun_id JOIN piles p ON p.id=g.pile_id
		WHERE o.status='charging'`)
	if err != nil {
		return
	}
	type stale struct {
		id, tid, gid, tu, wh int64
		startAt, lastAt      string
		pileStatus, deviceNo string
	}
	var list []stale
	for rows.Next() {
		var s stale
		if rows.Scan(&s.id, &s.tid, &s.gid, &s.tu, &s.startAt, &s.lastAt, &s.wh, &s.pileStatus, &s.deviceNo) == nil {
			list = append(list, s)
		}
	}
	rows.Close()

	for _, s := range list {
		// 活动基准：优先用最后一次遥测上报；还没上报过就用下单时间。
		base, err := time.Parse(time.RFC3339, s.startAt)
		if err != nil {
			base = time.Now()
		}
		if s.lastAt != "" {
			if t, e := time.Parse(time.RFC3339, s.lastAt); e == nil && t.After(base) {
				base = t
			}
		}
		if base.After(cutoff) {
			continue
		}
		// 收口：订单转待结算（按最后一次上报的电量结算），并释放枪。
		res, err := a.DB.Exec(`UPDATE orders SET status='pending_settle',end_at=? WHERE id=? AND status='charging'`, now(), s.id)
		if err != nil {
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		a.releaseGun(s.gid)
		reason := "充电超时无数据上报"
		if s.pileStatus == "offline" {
			reason = "充电桩离线且长时间无数据上报"
		}
		a.logf("stale charging order %d reaped: %s (pile=%s status=%s energy=%dWh)",
			s.id, reason, s.deviceNo, s.pileStatus, s.wh)
		// 立刻按最后一次上报的电量结算：订单已经确认结束，继续挂着只会
		// 让用户的预扣一直冻结。结算失败（如透支超限）时订单仍留在
		// pending_settle，由结算超时流程或人工结算兜底。
		if err := a.settleOrder(s.id); err != nil {
			a.logf("stale charging order %d settle deferred: %v", s.id, err)
		}
		a.enqueueNotify(s.tid, a.userIDOfTenantUser(s.tu), "auto_stopped", "充电已结束",
			reason+"，订单 "+strconv.FormatInt(s.id, 10)+" 已结束并按最后上报电量结算，充电枪已释放。", s.gid)
	}
}

func moneyText(cents int64) string {
	return strconv.FormatFloat(float64(cents)/100.0, 'f', 2, 64) + " 元"
}
