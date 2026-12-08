package app

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 报表与导出。
//
// 为什么需要：
//
//  1. 对账在当前实现下根本不可能完成 —— 全库没有任何导出能力，
//     运营只能看着「桩屏金额」和「平台账单」两张截图猜哪里对不上。
//     订单/流水 CSV 导出是最低要求。
//
//  2. 看板指标是错的：订单总数来自 ordersApi.list()，而该接口 LIMIT 500，
//     于是「订单总数」最大只能是 500 —— 站点跑上几个月后，看板显示的
//     「订单总数」永远停在 500，营收/电量更是完全没有。
//
//  3. 钱包余额与流水必须能对账：余额 = Σ流水金额。若两者不等，
//     说明有余额被绕过流水直接改写（人工改库、迁移事故、并发丢更新）。
//     对账报表直接把这个差额算出来。

// reportRange 解析 from/to 查询参数，返回 [起, 止) 的 RFC3339 边界。
// 格式 YYYY-MM-DD；缺省时返回零值（表示不限制）。
func reportRange(r *http.Request) (string, string, error) {
	q := r.URL.Query()
	from := strings.TrimSpace(q.Get("from"))
	to := strings.TrimSpace(q.Get("to"))
	loc := time.FixedZone("CST", 8*3600)
	start, end := "", ""
	if from != "" {
		t, err := time.ParseInLocation("2006-01-02", from, loc)
		if err != nil {
			return "", "", fail(400, "from 必须是 YYYY-MM-DD 格式")
		}
		start = t.Format(time.RFC3339)
	}
	if to != "" {
		t, err := time.ParseInLocation("2006-01-02", to, loc)
		if err != nil {
			return "", "", fail(400, "to 必须是 YYYY-MM-DD 格式")
		}
		// 结束日含当天：+1 天取零点。
		end = t.AddDate(0, 0, 1).Format(time.RFC3339)
	}
	return start, end, nil
}

// tenantScopeClause 返回订单/流水查询里的租户过滤条件。
func (a *App) tenantScopeClause(s Session, column string) (string, []any) {
	if s.Role == "super" {
		return "", nil
	}
	return " AND " + column + "=?", []any{s.TenantID}
}

// dashboardStats 看板聚合指标。
//
// 全部走 SQL 聚合，不再依赖「把前 500 条拉到前端再求和」，
// 因此指标不再随数据量增长而失真。
func (a *App) dashboardStats(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	loc := time.FixedZone("CST", 8*3600)
	now := time.Now().In(loc)
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).Format(time.RFC3339)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc).Format(time.RFC3339)

	// 租户过滤：超管看全部，租户管理员看本租户，普通用户只看自己。
	orderScope := ""
	var orderArgs []any
	if s.Role != "super" {
		orderScope = " AND tenant_id=?"
		orderArgs = append(orderArgs, s.TenantID)
	}
	if s.Role == "user" {
		orderScope = " AND tenant_user_id=?"
		orderArgs = append(orderArgs, s.TenantUserID)
	}

	period := func(since string) map[string]any {
		var cnt, amt, wh, settled int64
		q := `SELECT COUNT(*),COALESCE(SUM(amount_cents),0),COALESCE(SUM(energy_wh),0),
			COALESCE(SUM(CASE WHEN status='settled' THEN 1 ELSE 0 END),0)
			FROM orders WHERE start_at>=?` + orderScope
		args := append([]any{since}, orderArgs...)
		_ = a.DB.QueryRow(q, args...).Scan(&cnt, &amt, &wh, &settled)
		return map[string]any{
			"orders": cnt, "revenueCents": amt, "energyWh": wh, "settledOrders": settled,
		}
	}

	today := period(todayStart)
	month := period(monthStart)

	// 订单总数：不带时间窗口，也不受列表接口 LIMIT 影响。
	var totalOrders int64
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM orders WHERE 1=1`+orderScope, orderArgs...).Scan(&totalOrders)

	// 在充 / 待结算 / 预约
	var charging, pendingSettle int64
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM orders WHERE status='charging'`+orderScope, orderArgs...).Scan(&charging)
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM orders WHERE status='pending_settle'`+orderScope, orderArgs...).Scan(&pendingSettle)
	var activeRes int64
	resScope := ""
	var resArgs []any
	if s.Role != "super" {
		resScope = " AND tenant_id=?"
		resArgs = append(resArgs, s.TenantID)
	}
	if s.Role == "user" {
		resScope = " AND tenant_user_id=?"
		resArgs = append(resArgs, s.TenantUserID)
	}
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM reservations WHERE status IN ('pending','active')`+resScope, resArgs...).Scan(&activeRes)

	// 设备在线情况
	var piles, online, offline, pendingPile int64
	pileScope := ""
	var pileArgs []any
	if s.Role != "super" {
		pileScope = " AND tenant_id=?"
		pileArgs = append(pileArgs, s.TenantID)
	}
	_ = a.DB.QueryRow(`SELECT COUNT(*),COALESCE(SUM(CASE WHEN status='online' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='offline' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END),0) FROM piles WHERE 1=1`+pileScope, pileArgs...).
		Scan(&piles, &online, &offline, &pendingPile)

	// 钱包：总余额与冻结额
	var balance, frozen, walletUsers int64
	walletScope := ""
	var walletArgs []any
	if s.Role != "super" {
		walletScope = " AND tenant_id=?"
		walletArgs = append(walletArgs, s.TenantID)
	}
	if s.Role == "user" {
		walletScope = " AND tenant_user_id=?"
		walletArgs = append(walletArgs, s.TenantUserID)
	}
	_ = a.DB.QueryRow(`SELECT COALESCE(SUM(balance_cents),0),COALESCE(SUM(frozen_cents),0),COUNT(*) FROM wallets WHERE 1=1`+walletScope, walletArgs...).
		Scan(&balance, &frozen, &walletUsers)

	// 近 30 天收入趋势
	trendStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -29).Format(time.RFC3339)
	trend := make([]map[string]any, 0)
	trendRows, err := a.DB.Query(`SELECT substr(start_at,1,10) d, COUNT(*), COALESCE(SUM(amount_cents),0), COALESCE(SUM(energy_wh),0)
		FROM orders WHERE start_at>=?`+orderScope+` GROUP BY d ORDER BY d`, append([]any{trendStart}, orderArgs...)...)
	if err == nil {
		for trendRows.Next() {
			var d string
			var cnt, amt, wh int64
			if trendRows.Scan(&d, &cnt, &amt, &wh) == nil {
				trend = append(trend, map[string]any{
					"date": d, "orders": cnt, "revenueCents": amt, "energyWh": wh,
				})
			}
		}
		// 连接池只有 1 个连接：读完立刻关闭，别占着连接不放。
		trendRows.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"today": today,
		"month": month,
		"total": map[string]any{"orders": totalOrders},
		"running": map[string]any{
			"chargingOrders": charging, "pendingSettleOrders": pendingSettle, "activeReservations": activeRes,
		},
		"devices": map[string]any{
			"piles": piles, "online": online, "offline": offline, "pending": pendingPile,
		},
		"wallet": map[string]any{
			"totalBalanceCents": balance, "frozenCents": frozen, "userCount": walletUsers,
		},
		"trend": trend,
	})
}

// reconciliationReport 资金对账报表。
//
// 核心不变量：钱包余额 = Σ该用户所有流水金额。
// 报表把「流水推导余额」与「实际余额」都算出来，差额 diffCents 非 0 即为异常。
func (a *App) reconciliationReport(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	start, end, err := reportRange(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND l.tenant_id=?"
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		where += " AND l.tenant_user_id=?"
		args = append(args, s.TenantUserID)
	}
	if start != "" {
		where += " AND l.created_at>=?"
		args = append(args, start)
	}
	if end != "" {
		where += " AND l.created_at<?"
		args = append(args, end)
	}
	q := `SELECT l.tenant_id, l.tenant_user_id, tu.user_id, COALESCE(u.name,''), COALESCE(u.phone,''),
		COALESCE(SUM(CASE WHEN l.kind='recharge' THEN l.amount_cents ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN l.kind='refund' THEN l.amount_cents ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN l.kind='consume' THEN l.amount_cents ELSE 0 END),0)
		FROM wallet_ledgers l JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id` +
		where + ` GROUP BY l.tenant_id, l.tenant_user_id, tu.user_id, u.name, u.phone ORDER BY l.tenant_id, l.tenant_user_id`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	// 注意：DB 连接池只有 1 个连接，必须先把结果集读完并关闭，
	// 才能发起下一条查询 —— 在 rows.Next() 循环里嵌套 QueryRow 会死锁。
	type reconRow struct {
		tenantID, tuID, uid          int64
		name, phone                  string
		recharge, refund, consume    int64
	}
	var scanned []reconRow
	for rows.Next() {
		var r reconRow
		if err = rows.Scan(&r.tenantID, &r.tuID, &r.uid, &r.name, &r.phone, &r.recharge, &r.refund, &r.consume); err != nil {
			rows.Close()
			writeErr(w, err)
			return
		}
		scanned = append(scanned, r)
	}
	rows.Close()

	out := make([]map[string]any, 0)
	var sumRecharge, sumRefund, sumConsume int64
	for _, r := range scanned {
		var balance, frozen int64
		_ = a.DB.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, r.tenantID, r.tuID).
			Scan(&balance, &frozen)
		derived := r.recharge + r.refund + r.consume
		diff := balance - derived
		sumRecharge += r.recharge
		sumRefund += r.refund
		sumConsume += r.consume
		out = append(out, map[string]any{
			"tenantId": r.tenantID, "tenantUserId": r.tuID, "userId": r.uid, "name": r.name, "phone": r.phone,
			"rechargeCents": r.recharge, "refundCents": r.refund, "consumeCents": r.consume,
			"derivedBalanceCents": derived, "balanceCents": balance, "frozenCents": frozen,
			"diffCents": diff,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"summary": map[string]any{
			"rechargeCents": sumRecharge, "refundCents": sumRefund, "consumeCents": sumConsume,
			"netCents": sumRecharge + sumRefund + sumConsume,
		},
		"rows": out,
	})
}

// ordersReport 订单维度报表：按天 / 按用户 / 按场站聚合。
func (a *App) ordersReport(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	start, end, err := reportRange(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	groupBy := strings.TrimSpace(r.URL.Query().Get("groupBy"))
	if groupBy == "" {
		groupBy = "day"
	}
	var keyExpr, keyLabel string
	switch groupBy {
	case "day":
		keyExpr = "substr(o.start_at,1,10)"
		keyLabel = "日期"
	case "user":
		keyExpr = "CAST(o.tenant_user_id AS TEXT)"
		keyLabel = "用户ID"
	case "station":
		keyExpr = "CAST(o.station_id AS TEXT)"
		keyLabel = "场站ID"
	default:
		writeErr(w, fail(400, "groupBy 只支持 day / user / station"))
		return
	}
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND o.tenant_id=?"
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		where += " AND o.tenant_user_id=?"
		args = append(args, s.TenantUserID)
	}
	if start != "" {
		where += " AND o.start_at>=?"
		args = append(args, start)
	}
	if end != "" {
		where += " AND o.start_at<?"
		args = append(args, end)
	}
	q := `SELECT ` + keyExpr + ` k, COUNT(*), COALESCE(SUM(o.energy_wh),0),
		COALESCE(SUM(o.amount_cents),0), COALESCE(SUM(o.energy_fee_cents),0), COALESCE(SUM(o.service_fee_cents),0),
		COALESCE(SUM(CASE WHEN o.status='settled' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN o.status='charging' THEN 1 ELSE 0 END),0)
		FROM orders o` + where + ` GROUP BY k ORDER BY k`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	// 同上：连接池只有 1 个连接，先读完并关闭结果集，再做补充查询。
	type reportRow struct {
		key                        string
		cnt, wh, amt, ef, sf       int64
		settled, charging          int64
	}
	var scanned []reportRow
	for rows.Next() {
		var r reportRow
		if err = rows.Scan(&r.key, &r.cnt, &r.wh, &r.amt, &r.ef, &r.sf, &r.settled, &r.charging); err != nil {
			rows.Close()
			writeErr(w, err)
			return
		}
		scanned = append(scanned, r)
	}
	rows.Close()

	out := make([]map[string]any, 0)
	for _, r := range scanned {
		row := map[string]any{
			"key": r.key, "orders": r.cnt, "energyWh": r.wh, "amountCents": r.amt,
			"energyFeeCents": r.ef, "serviceFeeCents": r.sf,
			"settledOrders": r.settled, "chargingOrders": r.charging,
		}
		// 按用户/场站分组时补上可读名称。
		if groupBy == "user" {
			var name, phone string
			tuID, _ := strconv.ParseInt(r.key, 10, 64)
			_ = a.DB.QueryRow(`SELECT COALESCE(u.name,''),COALESCE(u.phone,'') FROM tenant_users tu JOIN users u ON u.id=tu.user_id WHERE tu.id=?`, tuID).
				Scan(&name, &phone)
			row["name"] = name
			row["phone"] = phone
		}
		if groupBy == "station" {
			var name string
			sid, _ := strconv.ParseInt(r.key, 10, 64)
			_ = a.DB.QueryRow(`SELECT COALESCE(name,'') FROM stations WHERE id=?`, sid).Scan(&name)
			row["name"] = name
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"groupBy": groupBy, "label": keyLabel, "rows": out})
}

// csvWriter 负责输出带 BOM 的 CSV。
//
// BOM 是必须的：没有它，Excel 打开中文 CSV 会按本地编码解析，全是乱码。
type csvWriter struct {
	w    http.ResponseWriter
	buf  strings.Builder
	rows int
}

func newCSVWriter(w http.ResponseWriter, filename string) *csvWriter {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	// Excel 需要 BOM 才知道这是 UTF-8。
	w.Write([]byte{0xEF, 0xBB, 0xBF})
	return &csvWriter{w: w}
}

// write 写一行。
func (c *csvWriter) write(fields ...string) {
	for i, f := range fields {
		if i > 0 {
			c.buf.WriteByte(',')
		}
		c.buf.WriteString(csvField(f))
	}
	c.buf.WriteString("\r\n")
	c.rows++
}

// flush 输出内容。
func (c *csvWriter) flush() {
	_, _ = c.w.Write([]byte(c.buf.String()))
}

// csvField 转义单个字段。
//
// 除了标准的引号转义，还要防 CSV 注入：Excel 会把以 = + - @ 开头的单元格
// 当成公式执行。运营导出后点一下就可能在本机执行任意命令。
func csvField(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if s != "" {
		switch s[0] {
		case '=', '+', '-', '@', '\t':
			s = "'" + s
		}
	}
	if strings.ContainsAny(s, `",`) {
		s = `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

// exportOrders 导出订单明细 CSV。
func (a *App) exportOrders(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	start, end, err := reportRange(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND o.tenant_id=?"
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		where += " AND o.tenant_user_id=?"
		args = append(args, s.TenantUserID)
	}
	if start != "" {
		where += " AND o.start_at>=?"
		args = append(args, start)
	}
	if end != "" {
		where += " AND o.start_at<?"
		args = append(args, end)
	}
	q := `SELECT o.id,o.status,o.start_at,o.end_at,o.settle_at,o.energy_wh,o.amount_cents,o.energy_fee_cents,
		o.service_fee_cents,COALESCE(st.name,''),COALESCE(g.gun_code,''),COALESCE(u.name,''),COALESCE(u.phone,''),o.trade_no
		FROM orders o JOIN stations st ON st.id=o.station_id
		JOIN tenant_users tu ON tu.id=o.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN guns g ON g.id=o.gun_id` + where + ` ORDER BY o.id`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()

	c := newCSVWriter(w, "orders-"+time.Now().Format("20060102-150405")+".csv")
	c.write("订单号", "状态", "开始时间", "结束时间", "结算时间", "电量(Wh)", "金额(元)", "电费(元)", "服务费(元)",
		"场站", "枪号", "用户姓名", "手机号", "交易流水号")
	for rows.Next() {
		var id, wh, amt, ef, sf int64
		var status, startAt, endAt, settleAt, station, gunCode, name, phone, tradeNo string
		if err = rows.Scan(&id, &status, &startAt, &endAt, &settleAt, &wh, &amt, &ef, &sf, &station, &gunCode, &name, &phone, &tradeNo); err != nil {
			writeErr(w, err)
			return
		}
		c.write(strconv.FormatInt(id, 10), orderStatusText(status), startAt, endAt, settleAt,
			strconv.FormatInt(wh, 10), yuanText(amt), yuanText(ef), yuanText(sf),
			station, gunCode, name, phone, tradeNo)
	}
	c.flush()
}

// exportLedgers 导出资金流水 CSV。
func (a *App) exportLedgers(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	start, end, err := reportRange(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND l.tenant_id=?"
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		where += " AND l.tenant_user_id=?"
		args = append(args, s.TenantUserID)
	}
	if start != "" {
		where += " AND l.created_at>=?"
		args = append(args, start)
	}
	if end != "" {
		where += " AND l.created_at<?"
		args = append(args, end)
	}
	q := `SELECT l.id,l.kind,l.amount_cents,l.balance_after,l.method,l.voucher_no,l.remark,l.biz_no,l.created_at,
		COALESCE(u.name,''),COALESCE(u.phone,''),COALESCE(op.name,''),COALESCE(op.phone,'')
		FROM wallet_ledgers l JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN users op ON op.id=l.operator_id` + where + ` ORDER BY l.id`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()

	c := newCSVWriter(w, "ledgers-"+time.Now().Format("20060102-150405")+".csv")
	c.write("流水号", "类型", "金额(元)", "变动后余额(元)", "方式", "凭证号", "备注", "幂等单号", "时间",
		"用户姓名", "手机号", "经办人", "经办人手机号")
	for rows.Next() {
		var id, amt, after int64
		var kind, method, voucher, remark, bizNo, createdAt, name, phone, opName, opPhone string
		if err = rows.Scan(&id, &kind, &amt, &after, &method, &voucher, &remark, &bizNo, &createdAt, &name, &phone, &opName, &opPhone); err != nil {
			writeErr(w, err)
			return
		}
		c.write(strconv.FormatInt(id, 10), ledgerKindText(kind), yuanText(amt), yuanText(after),
			method, voucher, remark, bizNo, createdAt, name, phone, opName, opPhone)
	}
	c.flush()
}

// exportReconciliation 导出资金对账 CSV。
func (a *App) exportReconciliation(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	start, end, err := reportRange(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND l.tenant_id=?"
		args = append(args, s.TenantID)
	}
	if start != "" {
		where += " AND l.created_at>=?"
		args = append(args, start)
	}
	if end != "" {
		where += " AND l.created_at<?"
		args = append(args, end)
	}
	q := `SELECT l.tenant_id, l.tenant_user_id, tu.user_id, COALESCE(u.name,''), COALESCE(u.phone,''),
		COALESCE(SUM(CASE WHEN l.kind='recharge' THEN l.amount_cents ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN l.kind='refund' THEN l.amount_cents ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN l.kind='consume' THEN l.amount_cents ELSE 0 END),0)
		FROM wallet_ledgers l JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id` +
		where + ` GROUP BY l.tenant_id, l.tenant_user_id, tu.user_id, u.name, u.phone ORDER BY l.tenant_id, l.tenant_user_id`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	// 连接池只有 1 个连接：先读完并关闭结果集，再逐行补查余额。
	type reconRow struct {
		tenantID, tuID, uid       int64
		name, phone               string
		recharge, refund, consume int64
	}
	var scanned []reconRow
	for rows.Next() {
		var r reconRow
		if err = rows.Scan(&r.tenantID, &r.tuID, &r.uid, &r.name, &r.phone, &r.recharge, &r.refund, &r.consume); err != nil {
			rows.Close()
			writeErr(w, err)
			return
		}
		scanned = append(scanned, r)
	}
	rows.Close()

	c := newCSVWriter(w, "reconciliation-"+time.Now().Format("20060102-150405")+".csv")
	c.write("租户ID", "用户ID", "姓名", "手机号", "充值合计(元)", "退款合计(元)", "消费合计(元)",
		"流水推导余额(元)", "实际余额(元)", "冻结(元)", "差额(元)")
	for _, r := range scanned {
		var balance, frozen int64
		_ = a.DB.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, r.tenantID, r.tuID).
			Scan(&balance, &frozen)
		derived := r.recharge + r.refund + r.consume
		c.write(strconv.FormatInt(r.tenantID, 10), strconv.FormatInt(r.uid, 10), r.name, r.phone,
			yuanText(r.recharge), yuanText(r.refund), yuanText(r.consume),
			yuanText(derived), yuanText(balance), yuanText(frozen), yuanText(balance-derived))
	}
	c.flush()
}

// yuanText 把分转成「元」文本（两位小数），用于导出。
func yuanText(cents int64) string {
	return fmt.Sprintf("%.2f", float64(cents)/100.0)
}

// orderStatusText 订单状态中文。
func orderStatusText(s string) string {
	switch s {
	case "charging":
		return "充电中"
	case "pending_settle":
		return "待结算"
	case "settled":
		return "已结算"
	case "cancelled":
		return "已取消"
	case "":
		return ""
	default:
		return s
	}
}

// ledgerKindText 流水类型中文。
func ledgerKindText(s string) string {
	switch s {
	case "recharge":
		return "充值"
	case "refund":
		return "退款"
	case "consume":
		return "消费"
	case "":
		return ""
	default:
		return s
	}
}
