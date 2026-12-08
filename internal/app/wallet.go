package app

import (
	"database/sql"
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
	query := `SELECT w.id,w.tenant_id,w.tenant_user_id,w.balance_cents,w.status,u.id,u.phone,u.name,COALESCE(t.name,'')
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
	query += ` ORDER BY w.id DESC`
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tenantID, tuID, balance, uid int64
		var status, phone, name, tenantName string
		if err = rows.Scan(&id, &tenantID, &tuID, &balance, &status, &uid, &phone, &name, &tenantName); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "tenantId": tenantID, "tenantUserId": tuID, "userId": uid,
			"balanceCents": balance, "status": status, "phone": phone, "name": name, "tenantName": tenantName})
	}
	writeJSON(w, http.StatusOK, out)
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
	query += ` ORDER BY l.id DESC LIMIT 500`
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
	writeJSON(w, http.StatusOK, out)
}

func (a *App) myWallet(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	id, balance, err := a.walletID(s.TenantID, s.TenantUserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "balanceCents": balance})
}

// myWallets 返回当前用户在所有租户下的钱包余额，仅包含本人钱包。
func (a *App) myWallets(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	rows, err := a.DB.Query(`SELECT w.id,w.tenant_id,w.tenant_user_id,w.balance_cents,w.status,COALESCE(t.name,''),COALESCE(u.name,''),COALESCE(u.phone,'')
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
		var id, tenantID, tuID, balance int64
		var status, tenantName, name, phone string
		if err = rows.Scan(&id, &tenantID, &tuID, &balance, &status, &tenantName, &name, &phone); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "tenantId": tenantID, "tenantUserId": tuID,
			"userId": s.UserID, "balanceCents": balance, "status": status, "tenantName": tenantName,
			"name": name, "phone": phone})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) myLedgers(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	rows, err := a.DB.Query(`SELECT l.kind,l.amount_cents,l.balance_after,l.method,l.voucher_no,l.remark,l.biz_no,l.created_at,
		COALESCE(l.operator_id,0),COALESCE(op.name,''),COALESCE(op.phone,''),COALESCE(u.name,''),COALESCE(u.phone,'')
		FROM wallet_ledgers l LEFT JOIN users op ON op.id=l.operator_id
		JOIN tenant_users tu ON tu.id=l.tenant_user_id JOIN users u ON u.id=tu.user_id
		WHERE l.tenant_id=? AND l.tenant_user_id=? ORDER BY l.id DESC LIMIT 200`, s.TenantID, s.TenantUserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var kind, method, voucher, remark, bizNo, created, operatorName, operatorPhone, name, phone string
		var amount, after, operatorID int64
		if err = rows.Scan(&kind, &amount, &after, &method, &voucher, &remark, &bizNo, &created,
			&operatorID, &operatorName, &operatorPhone, &name, &phone); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"kind": kind, "type": kind, "amountCents": amount, "balanceAfter": after,
			"method": method, "voucherNo": voucher, "remark": remark, "bizNo": bizNo, "createdAt": created,
			"name": name, "phone": phone,
			"operatorId": operatorID, "operatorName": operatorName, "operatorPhone": operatorPhone})
	}
	writeJSON(w, http.StatusOK, out)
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
	bizNo := strings.TrimSpace(req.BizNo)
	if bizNo == "" {
		prefix := "RC"
		if kind == "refund" {
			prefix = "RF"
		}
		bizNo = prefix + randomHex(12)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	// 幂等查询按租户 + 单号：biz_no 曾是全局唯一，租户 A 抢占某单号后，
	// 租户 B 的同号退款会命中这里并被当成「重复提交」直接返回成功，
	// 但用户实际一分钱没收到。改为租户内唯一后，此处必须带上 tenant_id。
	var existing int64
	if err = a.DB.QueryRow(`SELECT id FROM wallet_ledgers WHERE tenant_id=? AND biz_no=?`, tenantID, bizNo).Scan(&existing); err == nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": existing, "duplicate": true})
		return
	}
	wid, balance, err := a.walletID(tenantID, tuID)
	if err == sql.ErrNoRows && kind == "recharge" {
		// 充值时按当前租户自动创建钱包（建用户时不建钱包）。
		res, ierr := a.DB.Exec(`INSERT OR IGNORE INTO wallets(tenant_id,tenant_user_id,balance_cents,updated_at) VALUES(?,?,0,?)`, tenantID, tuID, now())
		if ierr != nil {
			writeErr(w, ierr)
			return
		}
		_ = res
		wid, balance, err = a.walletID(tenantID, tuID)
	}
	if err != nil {
		writeErr(w, fail(404, "钱包不存在"))
		return
	}
	if kind == "refund" {
		if balance < req.Amount {
			writeErr(w, fail(409, "退款金额超过当前余额"))
			return
		}
		var openOrders, openRes int
		if err = a.DB.QueryRow(`SELECT COUNT(*) FROM orders WHERE tenant_user_id=? AND status IN ('charging','pending_settle')`, tuID).Scan(&openOrders); err != nil {
			writeErr(w, err)
			return
		}
		if err = a.DB.QueryRow(`SELECT COUNT(*) FROM reservations WHERE tenant_user_id=? AND status IN ('pending','active')`, tuID).Scan(&openRes); err != nil {
			writeErr(w, err)
			return
		}
		if openOrders > 0 || openRes > 0 {
			writeErr(w, fail(409, "存在未关闭的订单或预约单，不能退款"))
			return
		}
	}
	after := balance + amount
	if after < 0 {
		writeErr(w, fail(409, "余额不足"))
		return
	}
	_, err = a.DB.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, tenantID, wid, tuID, kind, amount, after, req.Method, req.VoucherNo,
		req.Remark, s.UserID, bizNo, now())
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err = a.DB.Exec(`UPDATE wallets SET balance_cents=?,updated_at=? WHERE id=?`, after, now(), wid); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"balanceCents": after, "bizNo": bizNo})
	a.logf("wallet %s tenant=%d user=%d amount=%d balance=%d->%d bizNo=%s operator=%d",
		kind, tenantID, req.UserID, amount, balance, after, bizNo, s.UserID)

	var subject string
	if kind == "recharge" {
		subject = "充值到账"
	} else {
		subject = "退款到账"
	}
	a.enqueueNotify(tenantID, req.UserID, kind, subject,
		subject+"，金额 "+moneyText(req.Amount)+"，当前余额 "+moneyText(after)+"。")
}
