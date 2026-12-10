package app

import (
	"fmt"
	"github.com/jshmcz/ChargingHub/internal/clock"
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
	start, end := "", ""
	if from != "" {
		v, err := clock.ParseBusinessDate(from)
		if err != nil {
			return "", "", fail(400, "from 必须是 YYYY-MM-DD 格式")
		}
		start = v
	}
	if to != "" {
		v, err := clock.BusinessDateEnd(to)
		if err != nil {
			return "", "", fail(400, "to 必须是 YYYY-MM-DD 格式")
		}
		// 结束日含当天：边界取次日零点。
		end = v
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
	// 「今天/本月」按业务时区（东八区）切分，再转成 UTC 存储串去比较。
	// 早期这里直接用本地时区拼 RFC3339 边界，而订单存的是带偏移的时间戳，
	// 两边偏移不一致时字符串比较会错出 8 小时。
	todayStart := clock.Format2(clock.BusinessDayStart(clock.Now()))
	monthStart := clock.Format2(clock.BusinessMonthStart(clock.Now()))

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
	trendStart := clock.Format2(clock.BusinessDayStart(clock.Now()).AddDate(0, 0, -29))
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
		key                  string
		cnt, wh, amt, ef, sf int64
		settled, charging    int64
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

// exportMaxRows 是单次 CSV 导出的最大行数（不含表头）。
//
// 没有上限的话，导出「全年订单」会在一次请求里把几百万行拼进内存，
// 直接把进程撑爆。超出部分被丢弃并在日志里留痕 ——
// 对账场景应当按时间段分段导出，而不是一次性拉全量。
const exportMaxRows = 200000

// csvWriter 负责输出带 BOM 的 CSV。
//
// BOM 是必须的：没有它，Excel 打开中文 CSV 会按本地编码解析，全是乱码。
//
// 为什么要流式写而不是全部缓存到内存：
// 导出没有条数上限（用户可能导出整年的订单），
// 一次性拼进 strings.Builder 会在几百万行时把进程内存吃光 ——
// 一个导出按钮就能把整台机器拖垮。
type csvWriter struct {
	w    http.ResponseWriter
	buf  strings.Builder
	rows int
	// maxRows 是单次导出的行数上限（不含表头）。0 表示不限制。
	maxRows int
	// truncated 表示因为超出上限而提前结束。
	truncated bool
}

func newCSVWriter(w http.ResponseWriter, filename string) *csvWriter {
	return newCSVWriterLimit(w, filename, 0)
}

// newCSVWriterLimit 建立一个带行数上限的 CSV 输出。
func newCSVWriterLimit(w http.ResponseWriter, filename string, maxRows int) *csvWriter {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	// Excel 需要 BOM 才知道这是 UTF-8。
	_, _ = w.Write([]byte{0xEF, 0xBB, 0xBF})
	return &csvWriter{w: w, maxRows: maxRows}
}

// write 写一行。达到上限后不再累积，由 truncated 标记。
func (c *csvWriter) write(fields ...string) {
	if c.maxRows > 0 && c.rows >= c.maxRows {
		c.truncated = true
		return
	}
	// 缓冲区到一定大小就落盘，避免一次性占用大量内存。
	if c.buf.Len() >= 64*1024 {
		c.flush()
	}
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
	if c.buf.Len() == 0 {
		return
	}
	_, _ = c.w.Write([]byte(c.buf.String()))
	c.buf.Reset()
}

// csvField 转义单个字段。
//
// 除了标准的引号转义，还要防 CSV 注入：Excel 会把以 = + - @ 开头的单元格
// 当成公式执行。运营导出后点一下就可能在本机执行任意命令。
//
// 关键细节：**必须先去掉前导空白再判断**。
// 早期实现只看 s[0]，于是 " =cmd|'/C calc'!A0" 这种带前导空格的
// 载荷能绕过去 —— Excel 打开时会自己把前导空格去掉再当公式执行。
func csvField(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	// 去前导空白（含制表符）后再判定公式前缀。
	trimmed := strings.TrimLeft(s, " \t")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@', '\t':
			// 用单引号前缀把单元格降级为文本。
			s = "'" + s
		}
	}
	if strings.ContainsAny(s, `",`) {
		s = `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}

// exportTimeText 把库里的 UTC 时间戳转成**本地时间**文本。
//
// 为什么必须转：库里统一存 UTC（`2026-01-01T03:37:08Z`），
// 而运营看的是本地时间。直接导出 UTC 字符串，
// 一笔 11:37 的订单在表里显示成 03:37 ——
// 运营会以为系统算错了时间，导出件也就失去了对账价值。
//
// 无法解析的值原样返回（历史脏数据不能被静默改成空）。
func exportTimeText(s string) string {
	if s == "" {
		return ""
	}
	t, err := clock.Parse(s)
	if err != nil {
		return s
	}
	return t.In(clock.Location()).Format("2006-01-02 15:04:05")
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
		o.service_fee_cents,COALESCE(st.name,''),COALESCE(g.gun_code,''),COALESCE(p.device_no,''),
		COALESCE(u.name,''),COALESCE(u.phone,''),o.trade_no,o.pile_amount_cents
		FROM orders o JOIN stations st ON st.id=o.station_id
		JOIN tenant_users tu ON tu.id=o.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN guns g ON g.id=o.gun_id LEFT JOIN piles p ON p.id=g.pile_id` + where + ` ORDER BY o.id`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()

	c := newCSVWriterLimit(w, "orders-"+time.Now().Format("20060102-150405")+".csv", exportMaxRows)
	c.write("订单号", "状态", "开始时间", "结束时间", "结算时间", "电量(Wh)", "金额(元)", "电费(元)", "服务费(元)",
		"场站", "桩编号", "枪号", "用户姓名", "手机号", "交易流水号", "桩端金额(元)", "与桩端差额(元)")
	for rows.Next() {
		var id, wh, amt, ef, sf, pileAmt int64
		var status, startAt, endAt, settleAt, station, gunCode, deviceNo, name, phone, tradeNo string
		if err = rows.Scan(&id, &status, &startAt, &endAt, &settleAt, &wh, &amt, &ef, &sf, &station, &gunCode,
			&deviceNo, &name, &phone, &tradeNo, &pileAmt); err != nil {
			writeErr(w, err)
			return
		}
		// 桩端金额（0x3B 上报）= 0 表示桩端从未上报终值，
		// 这时不该算出「平台比桩端多收 35 元」这种假差额。
		diff := ""
		if pileAmt > 0 {
			diff = yuanText(amt - pileAmt)
		}
		c.write(strconv.FormatInt(id, 10), orderStatusText(status),
			exportTimeText(startAt), exportTimeText(endAt), exportTimeText(settleAt),
			strconv.FormatInt(wh, 10), yuanText(amt), yuanText(ef), yuanText(sf),
			station, deviceNo, gunCode, name, phone, tradeNo, yuanText(pileAmt), diff)
	}
	c.flush()
	if c.truncated {
		appLog.Printf("export orders truncated at %d rows", exportMaxRows)
	}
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
	q := `SELECT l.id,l.tenant_id,l.kind,l.amount_cents,l.balance_after,l.method,l.voucher_no,l.remark,l.biz_no,l.created_at,
		COALESCE(u.name,''),COALESCE(u.phone,''),COALESCE(op.name,''),COALESCE(op.phone,'')
		FROM wallet_ledgers l JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN users op ON op.id=l.operator_id` + where + ` ORDER BY l.id`
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()

	c := newCSVWriterLimit(w, "ledgers-"+time.Now().Format("20060102-150405")+".csv", exportMaxRows)
	// 租户ID 必须带上：超管导出的是全租户流水，
	// 没有租户列就没法按租户拆账。
	c.write("流水号", "租户ID", "类型", "金额(元)", "变动后余额(元)", "方式", "凭证号", "备注", "幂等单号", "时间",
		"用户姓名", "手机号", "经办人", "经办人手机号")
	for rows.Next() {
		var id, tenantID, amt, after int64
		var kind, method, voucher, remark, bizNo, createdAt, name, phone, opName, opPhone string
		if err = rows.Scan(&id, &tenantID, &kind, &amt, &after, &method, &voucher, &remark, &bizNo, &createdAt, &name, &phone, &opName, &opPhone); err != nil {
			writeErr(w, err)
			return
		}
		c.write(strconv.FormatInt(id, 10), strconv.FormatInt(tenantID, 10), ledgerKindText(kind),
			yuanText(amt), yuanText(after),
			method, voucher, remark, bizNo, exportTimeText(createdAt), name, phone, opName, opPhone)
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
	// 普通用户只能导出本人的对账数据，与 reconciliationReport/exportOrders 等接口一致。
	// 早期这里只按 tenant_id 过滤，user 角色能导出本租户全部用户的姓名、手机号与余额。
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

	c := newCSVWriterLimit(w, "reconciliation-"+time.Now().Format("20060102-150405")+".csv", exportMaxRows)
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

// listAnomalies 查询「平台账面与桩端上报不一致」的异常记录。
//
// 为什么需要这个接口：
// 设备网关在 0x3B 补送等场景会把账实差异写进 order_anomalies，
// 但此前只写不读 —— 运营只能让 DBA 查库才能看到「桩屏 35 元、平台 33.2 元」。
// 埋了检测点却没有查询出口，等于没埋。这里把异常暴露给运营后台，
// 并按租户隔离（异常表本身没有 tenant_id，必须 JOIN orders）。
func (a *App) listAnomalies(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND o.tenant_id=?"
		args = append(args, s.TenantID)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("orderId")); v != "" {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			where += " AND a.order_id=?"
			args = append(args, id)
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("deviceNo")); v != "" {
		where += " AND a.device_no=?"
		args = append(args, v)
	}
	if v := strings.TrimSpace(r.URL.Query().Get("reason")); v != "" {
		where += " AND a.reason=?"
		args = append(args, v)
	}
	limit, offset := pageParams(r, 100, 500)
	q := `SELECT a.id,a.order_id,a.device_no,a.reason,a.reported_wh,a.booked_wh,a.created_at,o.tenant_id
		FROM order_anomalies a JOIN orders o ON o.id=a.order_id` + where +
		` ORDER BY a.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, orderID, reportedWh, bookedWh, tenantID int64
		var deviceNo, reason, created string
		if err = rows.Scan(&id, &orderID, &deviceNo, &reason, &reportedWh, &bookedWh, &created, &tenantID); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "orderId": orderID, "tenantId": tenantID,
			"deviceNo": deviceNo, "reason": reason,
			"reportedWh": reportedWh, "bookedWh": bookedWh,
			"createdAt": created,
		})
	}
	writeJSON(w, http.StatusOK, out)
}
