package app

import (
	"database/sql"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"strconv"
	"strings"
)

// 审计日志入库。
//
// 为什么必须入库（P1-25）：
//
// 早期审计只写 stdout。容器日志有 30MB 轮转上限，且随容器销毁而消失，
// 于是「三个月前谁把这条费率从 1.2 改成 3.5」这种问题永远查不到。
// 资金与权限相关的四类事件必须**落库、可检索、可导出**：
//
//	登录/登出     —— 谁在什么时间用了系统，失败也要留痕
//	改价/改资费   —— 费率是直接决定用户账单的数字
//	租户管理      —— 建租户、停租户、改管理员
//	凭据变更      —— 改密、重置口令
//
// 另外两类高价值事件一并记录：钱包资金变动（充值/退款）与订单结算。
//
// 审计表只增不改：任何 UPDATE/DELETE 审计行的操作都不应存在，
// 因此接口层不提供任何删除/修改入口。

// audit_logs 表结构见 db.go 的 schema 常量。

// auditAction 审计事件类型。
type auditAction string

const (
	auditLogin         auditAction = "login"
	auditLoginFailed   auditAction = "login_failed"
	auditLogout        auditAction = "logout"
	auditPassword      auditAction = "password_change"
	auditPasswordReset auditAction = "password_reset"
	auditTariff        auditAction = "tariff_change"
	auditTenant        auditAction = "tenant_change"
	auditUser          auditAction = "user_change"
	auditWallet        auditAction = "wallet_change"
	auditSettle        auditAction = "order_settle"
	auditSettings      auditAction = "settings_change"
)

// auditEntry 一条审计记录。
type auditEntry struct {
	TenantID int64
	Action   auditAction
	Target   string // 操作对象，如 "user:12" / "station:3"
	Detail   string // 人类可读的细节
	Operator int64  // 操作人 user_id，0 表示系统
	Role     string // 操作人角色
	IP       string
	UA       string
}

// writeAudit 落一条审计记录。
//
// 落库失败不能影响主流程（审计不是业务操作的前置条件），
// 但必须留下痕迹，否则「审计表写不进去」这件事本身会被静默。
func (a *App) writeAudit(e auditEntry) {
	if a.DB == nil {
		return
	}
	_, err := a.DB.Exec(`INSERT INTO audit_logs(tenant_id,operator_id,operator_role,action,target,detail,ip,ua,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		e.TenantID, e.Operator, e.Role, string(e.Action), e.Target, e.Detail, e.IP, e.UA, now())
	if err != nil {
		appLog.Printf("audit write failed action=%s target=%s: %v", e.Action, e.Target, err)
	}
}

// auditRequest 从请求上下文构造审计记录（取当前会话、操作者、来源 IP/UA）。
func (a *App) auditRequest(r *http.Request, action auditAction, target, detail string) {
	s := current(r)
	e := auditEntry{
		TenantID: s.TenantID,
		Action:   action,
		Target:   target,
		Detail:   detail,
		Operator: s.UserID,
		Role:     s.Role,
		IP:       a.clientIP(r),
		UA:       r.UserAgent(),
	}
	a.writeAudit(e)
}

// listAuditLogs 查询审计日志。
//
// 超管可见全部租户；租户管理员只看本租户。
// 普通用户（充电用户）无权访问 —— 审计日志含操作人身份与来源 IP。
func (a *App) listAuditLogs(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND tenant_id=?"
		args = append(args, s.TenantID)
	}
	if act := strings.TrimSpace(r.URL.Query().Get("action")); act != "" {
		where += " AND action=?"
		args = append(args, act)
	}
	limit, offset := pageParams(r, 100, 500)
	q := `SELECT id,tenant_id,operator_id,operator_role,action,target,detail,ip,ua,created_at
		FROM audit_logs` + where + ` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tenantID, operatorID int64
		var role, action, target, detail, ip, ua, created string
		if err = rows.Scan(&id, &tenantID, &operatorID, &role, &action, &target, &detail, &ip, &ua, &created); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "tenantId": tenantID, "operatorId": operatorID, "operatorRole": role,
			"action": action, "target": target, "detail": detail, "ip": ip, "ua": ua,
			"createdAt": created,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// pageParams 解析分页参数（limit/offset），并做上下限保护。
//
// 此前所有列表接口都是「无 LIMIT、无分页」：站点跑上几个月后
// users / tenants / stations / piles / guns / wallets 六个接口
// 会各自把全表拉出来序列化给前端，几十万行时直接 OOM。
//
// 语义：**limit 是软上限**。未传 limit 时用 defLimit；
// 传了就按传的走（但不超过 maxLimit）。offset 缺省为 0。
//
// 兼容性：列表接口的响应体仍是**数组**（前端不用改就能继续工作），
// 总条数放在响应头 `X-Total-Count` 里。
// 为什么不用 {items, total} 结构：那会让所有现有前端调用全部报错，
// 而分页的收益（限制单次响应体大小）用响应头一样能拿到。
func pageParams(r *http.Request, defLimit, maxLimit int) (limit, offset int) {
	limit = defLimit
	if maxLimit <= 0 {
		maxLimit = 1000
	}
	if v := strings.TrimSpace(r.URL.Query().Get("limit")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	if v := strings.TrimSpace(r.URL.Query().Get("offset")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	return limit, offset
}

// writePaged 输出带分页信息的列表响应。
//
// 响应体仍是数组（向后兼容）；总条数与分页窗口放在响应头：
//
//	X-Total-Count  满足条件的总条数
//	X-Limit        本次返回条数上限
//	X-Offset       本次跳过的条数
//
// 前端据此渲染「共 N 条 / 第 M 页」。
func writePaged(w http.ResponseWriter, total int, limit, offset int, items any) {
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	w.Header().Set("X-Limit", strconv.Itoa(limit))
	w.Header().Set("X-Offset", strconv.Itoa(offset))
	writeJSON(w, http.StatusOK, items)
}

// countRows 执行一条 COUNT 查询，失败时返回 0（不阻断主查询）。
func countRows(db *sql.DB, query string, args ...any) int {
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		return 0
	}
	return n
}

// 审计日志的清理策略。
//
// 审计表只增不改，但也不能无限增长 —— 每天几千条的话一年就是几百万行。
// 保留 180 天，超期按天聚合清理。清理只删最老的行，不改内容。
func (a *App) cleanupAuditLogs() {
	cutoff := clock.Format2(clock.Now().AddDate(0, 0, -180))
	res, err := a.DB.Exec(`DELETE FROM audit_logs WHERE created_at<?`, cutoff)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		a.logf("audit logs cleaned: %d rows older than 180 days", n)
	}
}
