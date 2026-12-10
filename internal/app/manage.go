package app

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
)

// 删除接口 + 批量导入 + 订单部分退单。
//
// 这三块是 B 段「上线同期」里明确列出的缺口：
//   - 场站/桩/枪/租户都没有删除接口：运营误建的场站永远删不掉，
//     只能改名成「已废弃」来骗自己；
//   - 批量导入桩：现场一次上 20 根桩，逐个点「新建」是灾难；
//   - 订单级部分退单：只有整单退款，多充了钱只能全退，
//     运营只能走线下现金。

// deleteStation 删除场站。
//
// 删除是**软约束**：只要场站下还挂着桩、枪、订单或预约，一律拒绝。
// 理由很简单 —— 订单是资金凭据，桩与枪是设备资产，
// 删掉它们会让历史订单变成「指向不存在对象的孤儿」，
// 对账报表与导出 CSV 都会出现空洞。
//
// 误建的空场站（没有任何桩）可以直接删。
func (a *App) deleteStation(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	var tenantID int64
	query := `SELECT tenant_id FROM stations WHERE id=?`
	args := []any{id}
	if s.Role != "super" {
		query += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	if err = a.DB.QueryRow(query, args...).Scan(&tenantID); err != nil {
		writeErr(w, fail(404, "场站不存在"))
		return
	}
	// 统计引用：桩、枪、订单、预约。
	var piles, guns, orders, reservations int64
	_ = a.DB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM piles WHERE station_id=?),
		(SELECT COUNT(*) FROM guns g JOIN piles p ON p.id=g.pile_id WHERE p.station_id=?),
		(SELECT COUNT(*) FROM orders WHERE station_id=?),
		(SELECT COUNT(*) FROM reservations WHERE station_id=?)`, id, id, id, id).
		Scan(&piles, &guns, &orders, &reservations)
	if piles > 0 || guns > 0 || orders > 0 || reservations > 0 {
		writeErr(w, fail(409, "该场站下还有桩、枪、订单或预约，无法删除。请先停用并处理相关数据"))
		return
	}
	// 费率时段是场站的附属数据，一并清掉。
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.Exec(`DELETE FROM station_tariffs WHERE station_id=?`, id); err != nil {
		writeErr(w, err)
		return
	}
	if _, err = tx.Exec(`DELETE FROM stations WHERE id=?`, id); err != nil {
		writeErr(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	a.auditRequest(r, auditSettings, "station:"+itoa64(id), "deleted")
	writeJSON(w, http.StatusOK, true)
}

// deletePile 删除充电桩。
//
// 与场站同理：桩下还挂着枪、订单或预约时拒绝删除。
func (a *App) deletePile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	var tenantID int64
	query := `SELECT tenant_id FROM piles WHERE id=?`
	args := []any{id}
	if s.Role != "super" {
		query += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	if err = a.DB.QueryRow(query, args...).Scan(&tenantID); err != nil {
		writeErr(w, fail(404, "充电桩不存在"))
		return
	}
	var guns, orders, reservations int64
	_ = a.DB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM guns WHERE pile_id=?),
		(SELECT COUNT(*) FROM orders o JOIN guns g ON g.id=o.gun_id WHERE g.pile_id=?),
		(SELECT COUNT(*) FROM reservations rs JOIN guns g ON g.id=rs.gun_id WHERE g.pile_id=?)`, id, id, id).
		Scan(&guns, &orders, &reservations)
	if guns > 0 || orders > 0 || reservations > 0 {
		writeErr(w, fail(409, "该桩下还有充电枪、订单或预约，无法删除。请先停用该桩"))
		return
	}
	if _, err = a.DB.Exec(`DELETE FROM piles WHERE id=?`, id); err != nil {
		writeErr(w, err)
		return
	}
	a.auditRequest(r, auditSettings, "pile:"+itoa64(id), "deleted")
	writeJSON(w, http.StatusOK, true)
}

// deleteGun 删除充电枪。
//
// 与 deletePile 同口径：枪下只要还有订单或预约就不能删 ——
// 历史订单要能追溯到枪编号（16 位），枪被删了就再也对不回桩屏上的流水。
func (a *App) deleteGun(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	var tenantID int64
	query := `SELECT tenant_id FROM guns WHERE id=?`
	args := []any{id}
	if s.Role != "super" {
		query += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	if err = a.DB.QueryRow(query, args...).Scan(&tenantID); err != nil {
		writeErr(w, fail(404, "充电枪不存在"))
		return
	}
	var orders, reservations int64
	_ = a.DB.QueryRow(`SELECT
		(SELECT COUNT(*) FROM orders WHERE gun_id=?),
		(SELECT COUNT(*) FROM reservations WHERE gun_id=?)`, id, id).
		Scan(&orders, &reservations)
	if orders > 0 || reservations > 0 {
		writeErr(w, fail(409, "该枪还有订单或预约，无法删除"))
		return
	}
	if _, err = a.DB.Exec(`DELETE FROM guns WHERE id=?`, id); err != nil {
		writeErr(w, err)
		return
	}
	a.auditRequest(r, auditSettings, "gun:"+itoa64(id), "deleted")
	writeJSON(w, http.StatusOK, true)
}

// importPiles 批量导入充电桩。
//
// 一次上 20~50 根桩时逐个点「新建」不现实，运营往往拿一张 Excel 开工。
// 这里接受一个简单的 JSON 数组：每行是 {stationId, gunCount, deviceNo?}。
//
// 桩编号规则：areaCode + 8 位全局流水（与单根新建完全一致），
// 保证导入的桩与手工建的桩在编号体系上不冲突。
// pileImportItem 批量导入充电桩时的一行。
type pileImportItem struct {
	StationID int64  `json:"stationId"`
	GunCount  int    `json:"gunCount"`
	DeviceNo  string `json:"deviceNo"`
	// RatedPowerKw 额定功率（kW），0 表示未登记。
	RatedPowerKw float64 `json:"ratedPowerKw"`
	// MaintenanceStatus 人工标记的运维状态，空串按 normal。
	MaintenanceStatus string `json:"maintenanceStatus"`
}

func (a *App) importPiles(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StationID int64            `json:"stationId"`
		Items     []pileImportItem `json:"items"`
		// Text 是纯文本导入格式：每行一条，用逗号 / 空格 / 制表符分隔。
		// 第一列是桩编号（可留空由平台自动生成），第二列是枪数量（可留空，默认 1）。
		//
		// 为什么要有这个字段：H5 端运营拿手机对着 Excel 拍照/粘贴，
		// 让前端先解析成 JSON 再提交纯属多余，而且前端一改格式、
		// 后端就得跟着改。文本解析放在后端，两端共用一套规则。
		Text string `json:"text"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	items := req.Items
	if len(items) == 0 && strings.TrimSpace(req.Text) != "" {
		items = parsePileImportText(req.Text)
	}
	if len(items) == 0 {
		writeErr(w, fail(400, "导入列表为空"))
		return
	}
	if len(items) > 200 {
		writeErr(w, fail(400, "单次最多导入 200 根桩"))
		return
	}
	s := current(r)
	created := make([]map[string]any, 0)
	failed := make([]map[string]any, 0)
	for i, item := range items {
		stationID := item.StationID
		if stationID <= 0 {
			stationID = req.StationID
		}
		if stationID <= 0 {
			failed = append(failed, map[string]any{"index": i, "reason": "缺少场站"})
			continue
		}
		gunCount := item.GunCount
		if gunCount <= 0 {
			gunCount = 1
		}
		if gunCount > 32 {
			gunCount = 32
		}
		maintenance, err := normalizeMaintenanceStatus(item.MaintenanceStatus)
		if err != nil {
			failed = append(failed, map[string]any{"index": i, "reason": err.Error()})
			continue
		}
		ratedPower, err := normalizeRatedPowerKw(item.RatedPowerKw)
		if err != nil {
			failed = append(failed, map[string]any{"index": i, "reason": err.Error()})
			continue
		}
		deviceNo, gunCodes, err := a.createPileInternal(s, stationID, gunCount, item.DeviceNo, nil, ratedPower, maintenance)
		if err != nil {
			failed = append(failed, map[string]any{"index": i, "reason": err.Error()})
			continue
		}
		created = append(created, map[string]any{
			"index": i, "deviceNo": deviceNo, "gunCount": gunCount, "gunCodes": gunCodes,
			"ratedPowerKw": ratedPower, "maintenanceStatus": maintenance,
		})
	}
	a.auditRequest(r, auditSettings, "piles", "imported="+itoa64(int64(len(created)))+" failed="+itoa64(int64(len(failed))))
	writeJSON(w, http.StatusOK, map[string]any{"created": created, "failed": failed})
}

// parsePileImportText 解析纯文本格式的批量导入内容。
//
// 每行一条，分隔符可以是逗号 / 中文逗号 / 空格 / 制表符：
//
//	32068400000001,2      → 指定桩编号 + 2 把枪
//	32068400000002        → 指定桩编号，1 把枪
//	2                     → 只写枪数，桩编号由平台自动生成
//
// 空行与以 # 开头的注释行会被跳过。
//
// 列的语义（按出现顺序，不看分隔符）：
//   - 长度 ≥10 的纯数字字段是桩编号；
//   - 第一个数字是枪数；
//   - 第二个数字是额定功率（kW）。
//
// 为什么要按「长度 ≥10 的纯数字」来区分桩编号与枪数：
// 云快充 V1.6 的桩编号是 14 位 BCD，**全是数字**。
// 若不分，"32068400000001,2" 这行里的桩编号会被当成枪数
// （随后被截断到 32），真正想要的桩编号反而丢失 ——
// 而这正是文档里给出的示例格式，等于批量导入一直不工作。
//
// 例如：
//
//	32068400000001,2,120   → 桩号 32068400000001，2 把枪，120kW
//	32068400000002         → 桩号 32068400000002，1 把枪
//	2,120                  → 桩号自动生成，2 把枪，120kW
//	3                      → 桩号自动生成，3 把枪
func parsePileImportText(text string) []pileImportItem {
	out := make([]pileImportItem, 0)
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.FieldsFunc(line, func(r rune) bool {
			return r == ',' || r == '，' || r == ' ' || r == '\t' || r == ';'
		})
		item := pileImportItem{}
		numbers := 0
		for _, f := range fields {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			if isDeviceNoToken(f) {
				if item.DeviceNo == "" {
					item.DeviceNo = f
				}
				continue
			}
			if v, err := strconv.ParseFloat(f, 64); err == nil {
				switch numbers {
				case 0:
					item.GunCount = int(v)
				case 1:
					item.RatedPowerKw = v
				}
				numbers++
				continue
			}
			// 非数字 → 视为桩编号
			if item.DeviceNo == "" {
				item.DeviceNo = f
			}
		}
		if item.GunCount == 0 && item.DeviceNo == "" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// isDeviceNoToken 判断一个字段是否是桩编号。
//
// 判据是「长度 ≥10 的纯数字串」：云快充桩编号是 14 位 BCD，
// 现场铭牌号也常见 14~16 位纯数字；枪数与额定功率都是小数值。
func isDeviceNoToken(s string) bool {
	if len(s) < 10 {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// createPileInternal 建桩的内部实现（单根新建与批量导入共用）。
// 返回桩号与枪号列表。
//
// ratedPowerKw 是额定功率（kW），0 表示未登记；
// maintenance 是人工标记的运维状态（normal/fault/maintenance）。
func (a *App) createPileInternal(s Session, stationID int64, gunCount int, deviceNoOverride string, notifyEnabled *bool, ratedPowerKw float64, maintenance string) (string, []string, error) {
	// 桩必须归属其场站所在租户：普通角色锁定本租户，超管从场站反推租户。
	tenantID := s.TenantID
	st, err := a.getStation(stationID, tenantID)
	if err != nil && s.Role == "super" {
		err = a.DB.QueryRow(`SELECT id,tenant_id,name,address,area_code,area_name,default_start_time,start_threshold_cents,stop_threshold_cents,
			warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,
			contact_phone,business_hours,lng,lat,free_minutes,min_fee_cents,max_fee_cents,status
			FROM stations WHERE id=?`, stationID).
			Scan(&st.ID, &st.TenantID, &st.Name, &st.Address, &st.AreaCode, &st.AreaName, &st.DefaultStartTime, &st.StartThresholdCents,
				&st.StopThresholdCents, &st.WarnThresholdCents, &st.SettlementTimeoutHrs, &st.PriceCentsPerKWh,
				&st.ServiceFeeCentsPerKWh, &st.LossPercent, &st.TariffMode,
				&st.ContactPhone, &st.BusinessHours, &st.Lng, &st.Lat,
				&st.FreeMinutes, &st.MinFeeCents, &st.MaxFeeCents, &st.Status)
		if err == nil {
			tenantID = st.TenantID
		}
	}
	if err != nil {
		return "", nil, fail(404, "场站不存在")
	}
	if st.Status != "active" {
		return "", nil, fail(409, "场站已停用，不能新增充电桩")
	}
	// 桩编号按场站区划码 + 全局流水生成 16 位，忽略前端传入的设备编号。
	a.mu.Lock()
	seq, err := a.nextPileSeq()
	a.mu.Unlock()
	if err != nil {
		return "", nil, err
	}
	deviceNo := makePileNo(st.AreaCode, seq)
	if strings.TrimSpace(deviceNoOverride) != "" {
		// 允许运营指定桩号（现场按铭牌号录入），但必须全局唯一。
		deviceNo = strings.TrimSpace(deviceNoOverride)
		if len(deviceNo) > 32 {
			return "", nil, fail(400, "桩编号过长")
		}
	}
	tx, err := a.DB.Begin()
	if err != nil {
		return "", nil, err
	}
	notifyFlag := 1 // 未显式传入时默认开启，兼容旧客户端
	if notifyEnabled != nil && !*notifyEnabled {
		notifyFlag = 0
	}
	res, err := tx.Exec(`INSERT INTO piles(tenant_id,station_id,device_no,status,notify_enabled,maintenance_status,rated_power_kw,created_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		tenantID, stationID, deviceNo, "pending", notifyFlag, maintenance, ratedPowerKw, now())
	if err != nil {
		_ = tx.Rollback()
		if uniqueViolation(err) {
			return "", nil, fail(409, "桩编号 "+deviceNo+" 已存在")
		}
		return "", nil, err
	}
	pileID, _ := res.LastInsertId()
	gunCodes := make([]string, 0, gunCount)
	for i := 1; i <= gunCount; i++ {
		code := makeGunCode(deviceNo, i)
		token := randomHex(8)
		if token == "" {
			_ = tx.Rollback()
			return "", nil, fail(500, "随机数生成失败，请稍后重试")
		}
		if _, err = tx.Exec(`INSERT INTO guns(tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at) VALUES(?,?,?,?,?,?,?)`,
			tenantID, pileID, i, code, token, "idle", now()); err != nil {
			_ = tx.Rollback()
			if uniqueViolation(err) {
				return "", nil, fail(409, "枪号 "+code+" 已存在")
			}
			return "", nil, err
		}
		gunCodes = append(gunCodes, code)
	}
	if err = tx.Commit(); err != nil {
		return "", nil, err
	}
	return deviceNo, gunCodes, nil
}

// refundOrder 订单级部分退单。
//
// 场景：用户充了 100 元，充了 30 元就发现场站价格不对，
// 剩下的 70 元想退但订单已经结算 —— 早期只有整单退款接口，
// 运营只能线下退钱，平台账上那 70 元还挂着。
//
// 规则：
//   - 只能对**已结算**的订单退单；
//   - 退单金额不得超过该订单的实收金额；
//   - 同一订单累计退款不得超过实收金额（幂等保护）；
//   - 退款走标准钱包流水（kind='refund'），保持账实一致不变量；
//   - 部分退单后订单金额与退单金额都要留痕（tariff_detail 里记）。
func (a *App) refundOrder(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		AmountCents int64  `json:"amountCents"`
		Remark      string `json:"remark"`
		BizNo       string `json:"bizNo"`
	}
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.AmountCents <= 0 {
		writeErr(w, fail(400, "退款金额必须大于 0"))
		return
	}
	if req.AmountCents > maxWalletAmountCents {
		writeErr(w, fail(400, "单次退款金额超出上限"))
		return
	}
	s := current(r)
	var tenantID, tuID, paid, refunded int64
	var status string
	query := `SELECT o.tenant_id,o.tenant_user_id,o.amount_cents,o.status,
		COALESCE((SELECT SUM(l.amount_cents) FROM wallet_ledgers l
			WHERE l.tenant_user_id=o.tenant_user_id AND l.tenant_id=o.tenant_id
			AND l.kind='refund' AND l.biz_no LIKE 'OR:'||o.id||':%'),0)
		FROM orders o WHERE o.id=?`
	args := []any{id}
	if s.Role != "super" {
		query += ` AND o.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if err = a.DB.QueryRow(query, args...).Scan(&tenantID, &tuID, &paid, &status, &refunded); err != nil {
		writeErr(w, fail(404, "订单不存在"))
		return
	}
	if status != "settled" {
		writeErr(w, fail(409, "只能对已结算的订单退单"))
		return
	}
	if paid <= 0 {
		writeErr(w, fail(409, "该订单没有可退金额"))
		return
	}
	if refunded+req.AmountCents > paid {
		writeErr(w, fail(409, "退单金额超过该订单可退金额（剩余 "+
			moneyText(paid-refunded)+"）"))
		return
	}
	// 退单单号必须能追溯到订单：统一用 OR:<orderID>:<random> 前缀。
	// 客户端提供的 bizNo 只作为幂等票据的一部分，仍要经过字符校验。
	randomPart := randomHex(12)
	if randomPart == "" {
		writeErr(w, fail(500, "随机数生成失败，请稍后重试"))
		return
	}
	orderBizNo := "OR:" + strconv.FormatInt(id, 10) + ":" + randomPart
	if raw := strings.TrimSpace(req.BizNo); raw != "" {
		if len(raw) > 64 || !safeBizToken(raw) {
			writeErr(w, fail(400, "幂等单号只能包含字母、数字、下划线或短横线，且不超过 64 位"))
			return
		}
		orderBizNo = "OR:" + strconv.FormatInt(id, 10) + ":" + raw
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	var existing int64
	if err = tx.QueryRow(`SELECT id FROM wallet_ledgers WHERE tenant_id=? AND biz_no=?`, tenantID, orderBizNo).Scan(&existing); err == nil {
		_ = tx.Rollback()
		writeErr(w, fail(409, "该退单号已使用"))
		return
	} else if err != sql.ErrNoRows {
		writeErr(w, err)
		return
	}
	// 累计退款上限必须在锁内、事务里**重新读取**：
	// 上面的 refunded 是在 a.mu.Lock() 之前用 a.DB 读的，两个并发退单会
	// 各自读到「还没退过」的旧值而双双通过校验；退单号又是每次随机生成，
	// 幂等检查挡不住第二笔 —— 结果累计退款突破订单实收，平台多退钱。
	// 这里在持锁的事务内用 tx 重新 SUM，读到的是前一笔已提交的退款，
	// 超限时整笔回滚，保证「累计退款 <= 实收」的资金不变量。
	var refundedInTx int64
	if err = tx.QueryRow(`SELECT COALESCE(SUM(l.amount_cents),0) FROM wallet_ledgers l
		WHERE l.tenant_user_id=? AND l.tenant_id=?
		AND l.kind='refund' AND l.biz_no LIKE 'OR:'||?||':%'`, tuID, tenantID, id).Scan(&refundedInTx); err != nil {
		writeErr(w, err)
		return
	}
	if refundedInTx+req.AmountCents > paid {
		writeErr(w, fail(409, "退单金额超过该订单可退金额（剩余 "+
			moneyText(paid-refundedInTx)+"）"))
		return
	}

	var wid, balance, frozen int64
	if err = tx.QueryRow(`SELECT id,balance_cents,frozen_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`,
		tenantID, tuID).Scan(&wid, &balance, &frozen); err != nil {
		writeErr(w, fail(404, "钱包不存在"))
		return
	}
	after := balance + req.AmountCents
	if _, err = tx.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(?,?,?, 'refund', ?,?, 'order_refund', '', ?, ?, ?, ?)`,
		tenantID, wid, tuID, req.AmountCents, after, req.Remark, s.UserID, orderBizNo, now()); err != nil {
		writeErr(w, err)
		return
	}
	res, err := tx.Exec(`UPDATE wallets SET balance_cents=balance_cents+?,updated_at=? WHERE id=?`, req.AmountCents, now(), wid)
	if err != nil {
		writeErr(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, fail(409, "退款失败，钱包状态已变更"))
		return
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	a.logf("order refund order=%d tenant=%d amount=%d balance=%d->%d", id, tenantID, req.AmountCents, balance, after)
	a.auditRequest(r, auditWallet, "order:"+itoa64(id),
		"refund="+itoa64(req.AmountCents)+" bizNo="+orderBizNo)
	a.enqueueMessage(tenantID, a.userIDOfTenantUser(tuID), "订单退款",
		"订单 "+strconv.FormatInt(id, 10)+" 已退款 "+moneyText(req.AmountCents)+"，当前余额 "+moneyText(after)+"。")
	writeJSON(w, http.StatusOK, map[string]any{
		"orderId": id, "amountCents": req.AmountCents, "balanceCents": after, "bizNo": orderBizNo,
	})
}
