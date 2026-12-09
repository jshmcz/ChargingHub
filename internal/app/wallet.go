package app

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

type walletTxReq struct {
	TenantID  int64  `json:"tenantId"`
	UserID    int64  `json:"userId"`
	Amount    int64  `json:"amountCents"`
	Method    string `json:"method"`
	VoucherNo string `json:"voucherNo"`
	Remark    string `json:"remark"`
	BizNo     string `json:"bizNo"`
}

func (a *App) tenantUserID(tenantID, userID int64) (int64, error) {
	var tuID int64
	err := a.DB.QueryRow(`SELECT id FROM tenant_users WHERE tenant_id=? AND user_id=?`, tenantID, userID).Scan(&tuID)
	return tuID, err
}

func (a *App) tenantUserRole(tenantUserID int64) (string, error) {
	var role string
	err := a.DB.QueryRow(`SELECT role FROM tenant_users WHERE id=?`, tenantUserID).Scan(&role)
	return role, err
}

func (a *App) walletID(tenantID, tuID int64) (int64, int64, error) {
	var id, balance int64
	err := a.DB.QueryRow(`SELECT id,balance_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, tenantID, tuID).Scan(&id, &balance)
	return id, balance, err
}

func (a *App) listWallets(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	userID, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT w.id,w.tenant_id,w.tenant_user_id,w.balance_cents,w.frozen_cents,w.status,u.id,u.phone,u.name,COALESCE(t.name,'')
		FROM wallets w JOIN tenant_users tu ON tu.id=w.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN tenants t ON t.id=w.tenant_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND w.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		query += ` AND w.tenant_user_id=?`
		args = append(args, s.TenantUserID)
	}
	if userID > 0 {
		query += ` AND u.id=?`
		args = append(args, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	// 分页：总数与当页数据分别查询，WHERE 条件保持一致。
	countQuery := `SELECT COUNT(*)
		FROM wallets w JOIN tenant_users tu ON tu.id=w.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN tenants t ON t.id=w.tenant_id WHERE 1=1`
	countArgs := []any{}
	if s.Role != "super" {
		countQuery += ` AND w.tenant_id=?`
		countArgs = append(countArgs, s.TenantID)
	}
	if s.Role == "user" {
		countQuery += ` AND w.tenant_user_id=?`
		countArgs = append(countArgs, s.TenantUserID)
	}
	if userID > 0 {
		countQuery += ` AND u.id=?`
		countArgs = append(countArgs, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		countQuery += clause
		countArgs = append(countArgs, kargs...)
	}
	total := countRows(a.DB, countQuery, countArgs...)

	limit, offset := pageParams(r, 200, 1000)
	query += ` ORDER BY w.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tenantID, tuID, balance, frozen, uid int64
		var status, phone, name, tenantName string
		if err = rows.Scan(&id, &tenantID, &tuID, &balance, &frozen, &status, &uid, &phone, &name, &tenantName); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "tenantId": tenantID, "tenantUserId": tuID, "userId": uid,
			"balanceCents": balance, "frozenCents": frozen, "availableCents": balance - frozen,
			"status": status, "phone": phone, "name": name, "tenantName": tenantName})
	}
	writePaged(w, total, limit, offset, out)
}

func (a *App) listLedgers(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	userID, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT l.id,l.kind,l.amount_cents,l.balance_after,l.method,l.voucher_no,l.remark,l.biz_no,l.created_at,u.phone,u.name,u.id,
		COALESCE(l.operator_id,0),COALESCE(op.name,''),COALESCE(op.phone,'')
		FROM wallet_ledgers l JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN users op ON op.id=l.operator_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND l.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		query += ` AND l.tenant_user_id=?`
		args = append(args, s.TenantUserID)
	}
	if userID > 0 {
		query += ` AND u.id=?`
		args = append(args, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	countQuery := `SELECT COUNT(*)
		FROM wallet_ledgers l JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN users op ON op.id=l.operator_id WHERE 1=1`
	countArgs := []any{}
	if s.Role != "super" {
		countQuery += ` AND l.tenant_id=?`
		countArgs = append(countArgs, s.TenantID)
	}
	if s.Role == "user" {
		countQuery += ` AND l.tenant_user_id=?`
		countArgs = append(countArgs, s.TenantUserID)
	}
	if userID > 0 {
		countQuery += ` AND u.id=?`
		countArgs = append(countArgs, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		countQuery += clause
		countArgs = append(countArgs, kargs...)
	}
	total := countRows(a.DB, countQuery, countArgs...)

	limit, offset := pageParams(r, 200, 1000)
	query += ` ORDER BY l.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, userID, operatorID int64
		var kind, method, voucher, remark, bizNo, created, phone, name, operatorName, operatorPhone string
		var amount, after int64
		if err = rows.Scan(&id, &kind, &amount, &after, &method, &voucher, &remark, &bizNo, &created, &phone, &name, &userID,
			&operatorID, &operatorName, &operatorPhone); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "kind": kind, "type": kind, "amountCents": amount, "balanceAfter": after,
			"method": method, "voucherNo": voucher, "remark": remark, "bizNo": bizNo, "createdAt": created,
			"phone": phone, "name": name, "userId": userID,
			"operatorId": operatorID, "operatorName": operatorName, "operatorPhone": operatorPhone})
	}
	writePaged(w, total, limit, offset, out)
}

func (a *App) myWallet(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	wb, err := a.walletBalanceOf(s.TenantID, s.TenantUserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": wb.WalletID, "balanceCents": wb.Balance,
		"frozenCents": wb.Frozen, "availableCents": wb.Available})
}

// myWallets 返回当前用户在所有租户下的钱包余额，仅包含本人钱包。
func (a *App) myWallets(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	rows, err := a.DB.Query(`SELECT w.id,w.tenant_id,w.tenant_user_id,w.balance_cents,w.frozen_cents,w.status,COALESCE(t.name,''),COALESCE(u.name,''),COALESCE(u.phone,'')
		FROM wallets w JOIN tenant_users tu ON tu.id=w.tenant_user_id JOIN users u ON u.id=tu.user_id
		LEFT JOIN tenants t ON t.id=w.tenant_id
		WHERE tu.user_id=? AND tu.status='active' ORDER BY w.tenant_id`, s.UserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tenantID, tuID, balance, frozen int64
		var status, tenantName, name, phone string
		if err = rows.Scan(&id, &tenantID, &tuID, &balance, &frozen, &status, &tenantName, &name, &phone); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "tenantId": tenantID, "tenantUserId": tuID,
			"userId": s.UserID, "balanceCents": balance, "frozenCents": frozen, "availableCents": balance - frozen,
			"status": status, "tenantName": tenantName, "name": name, "phone": phone})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) myLedgers(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	// 分页：个人流水也可能很多（高频充电用户一天几十条）。
	limit, offset := pageParams(r, 100, 500)
	total := countRows(a.DB, `SELECT COUNT(*) FROM wallet_ledgers l
		JOIN tenant_users tu ON tu.id=l.tenant_user_id
		WHERE l.tenant_id=? AND l.tenant_user_id=?`, s.TenantID, s.TenantUserID)
	rows, err := a.DB.Query(`SELECT l.id,l.kind,l.amount_cents,l.balance_after,l.method,l.voucher_no,l.remark,l.biz_no,l.created_at,
		COALESCE(l.operator_id,0),COALESCE(op.name,''),COALESCE(op.phone,''),COALESCE(u.name,''),COALESCE(u.phone,'')
		FROM wallet_ledgers l LEFT JOIN users op ON op.id=l.operator_id
		JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id
		WHERE l.tenant_id=? AND l.tenant_user_id=? ORDER BY l.id DESC LIMIT ? OFFSET ?`,
		s.TenantID, s.TenantUserID, limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var kind string
		var method, voucher, remark, bizNo, created, operatorName, operatorPhone, name, phone string
		var amount, after, operatorID int64
		if err = rows.Scan(&id, &kind, &amount, &after, &method, &voucher, &remark, &bizNo, &created,
			&operatorID, &operatorName, &operatorPhone, &name, &phone); err != nil {
			writeErr(w, err)
			return
		}
		// id 是流水主键。早期个人流水接口不返回它，
		// 前端拿不到唯一标识，只能按索引去重 —— 分页后同一条流水会重复出现。
		// kind 是 TEXT（recharge/consume/refund），必须按字符串扫描：
		// 早期误写成 int64，只要有流水就 Scan 失败 → 500，H5 流水页整页不可用。
		out = append(out, map[string]any{"id": id, "kind": kind, "type": kind, "amountCents": amount, "balanceAfter": after,
			"method": method, "voucherNo": voucher, "remark": remark, "bizNo": bizNo, "createdAt": created,
			"name": name, "phone": phone,
			"operatorId": operatorID, "operatorName": operatorName, "operatorPhone": operatorPhone})
	}
	writePaged(w, total, limit, offset, out)
}

func (a *App) recharge(w http.ResponseWriter, r *http.Request) {
	a.walletMutation(w, r, "recharge", 1)
}

func (a *App) refund(w http.ResponseWriter, r *http.Request) {
	a.walletMutation(w, r, "refund", -1)
}

func (a *App) walletMutation(w http.ResponseWriter, r *http.Request, kind string, sign int64) {
	var req walletTxReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Amount <= 0 {
		writeErr(w, fail(400, "金额必须大于 0"))
		return
	}
	if req.Amount > maxWalletAmountCents {
		writeErr(w, fail(400, "单次金额超出上限"))
		return
	}
	s := current(r)
	tenantID, err := scopeTenant(r, req.TenantID)
	if err != nil {
		writeErr(w, err)
		return
	}
	tuID, err := a.tenantUserID(tenantID, req.UserID)
	if err != nil {
		writeErr(w, fail(404, "用户不属于当前租户"))
		return
	}
	targetRole, err := a.tenantUserRole(tuID)
	if err != nil || targetRole != "user" {
		writeErr(w, fail(403, "只能对充电用户进行充值或退款"))
		return
	}
	amount := sign * req.Amount
	bizNo, err := a.normalizeBizNo(kind, tenantID, req.BizNo)
	if err != nil {
		writeErr(w, err)
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	// 流水写入与余额更新必须在同一事务内。
	// 早期实现是两条各自自动提交的 Exec：中间崩溃、磁盘写满或 DB 忙超时，
	// 都会留下「流水已写、余额没动」的账实不符，而且**不可自愈** ——
	// 幂等键已经写进流水表，用同一个 bizNo 重试会被幂等查询当成重复提交，
	// 余额永远补不上，只能人工改库。
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	defer func() { _ = tx.Rollback() }()

	// 幂等查询放进事务，避免 check-then-act 竞态。
	// 幂等查询按租户 + 单号：biz_no 曾是全局唯一，租户 A 抢占某单号后，
	// 租户 B 的同号退款会命中这里并被当成「重复提交」直接返回成功，
	// 但用户实际一分钱没收到。改为租户内唯一后，此处必须带上 tenant_id。
	var existing int64
	err = tx.QueryRow(`SELECT id FROM wallet_ledgers WHERE tenant_id=? AND biz_no=?`, tenantID, bizNo).Scan(&existing)
	if err == nil {
		_ = tx.Rollback()
		writeJSON(w, http.StatusOK, map[string]any{"id": existing, "duplicate": true})
		return
	}
	if err != sql.ErrNoRows {
		writeErr(w, err)
		return
	}

	var wid, balance, frozen int64
	err = tx.QueryRow(`SELECT id,balance_cents,frozen_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, tenantID, tuID).Scan(&wid, &balance, &frozen)
	if err == sql.ErrNoRows && kind == "recharge" {
		// 充值时按当前租户自动创建钱包（建用户时不建钱包）。
		if _, err = tx.Exec(`INSERT OR IGNORE INTO wallets(tenant_id,tenant_user_id,balance_cents,updated_at) VALUES(?,?,0,?)`, tenantID, tuID, now()); err != nil {
			writeErr(w, err)
			return
		}
		err = tx.QueryRow(`SELECT id,balance_cents,frozen_cents FROM wallets WHERE tenant_id=? AND tenant_user_id=?`, tenantID, tuID).Scan(&wid, &balance, &frozen)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if kind == "refund" {
		if frozen > 0 {
			// 有钱被预扣冻结（充电中或待结算），退走这笔钱会导致结算时透支。
			writeErr(w, fail(409, "存在预扣冻结金额，不能退款"))
			return
		}
		if balance < req.Amount {
			writeErr(w, fail(409, "退款金额超过当前余额"))
			return
		}
		// 未闭合订单的占用额度。
		//
		// 早期实现只要存在 charging/pending_settle 订单就整笔拒绝退款。
		// 但订单结束（0x3B 已到、已结算）后本就该放行；若订单因结算失败
		// 长期挂在 pending_settle，用户会被永久卡住无法退款。
		//
		// 现在改为按「该订单预计还要扣多少钱」折算额度：
		//   - charging 订单：按其当前电量与场站电价预估待扣金额；
		//   - pending_settle 且电量已终值确认：按该电量预估待扣金额；
		//   - pending_settle 但电量未确认（用户刚停止、0x3B 未到）：
		//     按预扣额保守估算（预扣额是启动时承诺的最低消费）。
		// 只有当「退款后余额不足以覆盖全部待扣金额」时才拒绝，
		// 且允许退到刚好够用的额度 —— 用户不必为了一笔小额退款放弃全部余额。
		reserved, err := a.reservedAmountInTx(tx, tenantID, tuID)
		if err != nil {
			writeErr(w, err)
			return
		}
		if balance-req.Amount < reserved {
			writeErr(w, fail(409, fmt.Sprintf("存在未完成的充电，可退金额不超过 %.2f 元（需保留待结算金额 %.2f 元）",
				float64(balance-reserved)/100.0, float64(reserved)/100.0)))
			return
		}
		var openRes int
		if err = tx.QueryRow(`SELECT COUNT(*) FROM reservations WHERE tenant_user_id=? AND status IN ('pending','active')`, tuID).Scan(&openRes); err != nil {
			writeErr(w, err)
			return
		}
		if openRes > 0 {
			writeErr(w, fail(409, "存在未关闭的预约单，不能退款"))
			return
		}
	}
	after := balance + amount
	// 退款（sign<0）不得把余额退成负数；充值（sign>0）只是让余额增加，
	// 即使充完仍为负数也合法 —— 结算允许负余额后，欠款必须允许分次小额冲抵，
	// 否则用户得一次性足额还清，与「后续充值自动冲抵欠款」的设计相悖。
	// 两道余额守卫都只在退款方向生效。
	if sign < 0 && after < 0 {
		writeErr(w, fail(409, "余额不足"))
		return
	}
	if _, err = tx.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, tenantID, wid, tuID, kind, amount, after, req.Method, req.VoucherNo,
		req.Remark, s.UserID, bizNo, now()); err != nil {
		writeErr(w, err)
		return
	}
	// 余额用原子增量更新，避免并发覆盖（读-改-写丢更新）。
	// 退款方向带余额下限守卫（不得退成负）；充值方向无下限（可分次冲抵欠款）。
	var res sql.Result
	if sign < 0 {
		res, err = tx.Exec(`UPDATE wallets SET balance_cents=balance_cents+?,updated_at=? WHERE id=? AND balance_cents+?>=0`,
			amount, now(), wid, amount)
	} else {
		res, err = tx.Exec(`UPDATE wallets SET balance_cents=balance_cents+?,updated_at=? WHERE id=?`,
			amount, now(), wid)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, fail(409, "余额不足"))
		return
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"balanceCents": after, "bizNo": bizNo})
	a.logf("wallet %s tenant=%d user=%d amount=%d balance=%d->%d bizNo=%s operator=%d",
		kind, tenantID, req.UserID, amount, balance, after, bizNo, s.UserID)
	a.auditRequest(r, auditWallet, "wallet:"+itoa64(wid),
		"kind="+kind+" amount="+itoa64(amount)+" bizNo="+bizNo+" balance="+itoa64(balance)+"->"+itoa64(after))

	var subject string
	if kind == "recharge" {
		subject = "充值到账"
	} else {
		subject = "退款到账"
	}
	a.enqueueNotify(tenantID, req.UserID, kind, subject,
		subject+"，金额 "+moneyText(req.Amount)+"，当前余额 "+moneyText(after)+"。")
}

// normalizeBizNo 生成钱包流水的幂等单号。
//
// 客户端提供的 bizNo 只能当作「幂等票据」，不能直接当唯一键使用。
// 结算流水的单号是「CS+订单号」，而订单号是全局自增、完全可预测的：
// 若客户端能直接占用这个命名空间，就可以先发一笔 1 分钱的充值把单号占住，
// 后续该订单结算时命中幂等查询、整笔扣款被跳过 —— 用户白嫖充电且账实不符。
//
// 因此客户端单号统一加「类型:租户ID:」前缀；
// 服务端生成的结算单号保持原样（历史已结算流水依赖它做幂等匹配）。
func (a *App) normalizeBizNo(kind string, tenantID int64, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		prefix := "RC"
		if kind == "refund" {
			prefix = "RF"
		}
		suffix := randomHex(12)
		if suffix == "" {
			return "", fail(500, "随机数生成失败，请稍后重试")
		}
		return prefix + suffix, nil
	}
	if len(raw) > 64 || !safeBizToken(raw) {
		return "", fail(400, "幂等单号只能包含字母、数字、下划线或短横线，且不超过 64 位")
	}
	return kind + ":" + strconv.FormatInt(tenantID, 10) + ":" + raw, nil
}

// safeBizToken 判断幂等单号是否只含安全字符，避免把任意文本塞进 biz_no。
func safeBizToken(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}
