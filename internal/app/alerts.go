package app

import (
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 告警中心 + 站内信 + 设备远程指令。
//
// 这三块在早期实现里完全缺失：
//   - 桩离线、结算失败、通知失败只写 stdout，运营没有任何感知渠道；
//   - 站内信不存在，用户只能收到邮件（而邮件依赖 SMTP 配置，
//     没配 SMTP 的站点等于完全没有通知）；
//   - 远程重启（0x92）与计费模型下发（0x58）在协议层早就实现了，
//     但 SendCommand 的调用点为零 —— 能力存在却没有任何入口。

// alertLevel 告警级别。
const (
	alertLevelInfo  = "info"
	alertLevelWarn  = "warning"
	alertLevelError = "error"
)

// raiseAlert 产生一条告警。
//
// 去重策略：同一 (category, device_no) 在 30 分钟内只留一条，
// 否则「某桩一直离线」会在每轮调度里刷出几十条同类告警，把真正的告警淹掉。
func (a *App) raiseAlert(tenantID int64, level, category, title, detail, deviceNo string) {
	if a.DB == nil {
		return
	}
	if level == "" {
		level = alertLevelInfo
	}
	// 去重：同类同设备的未确认告警在窗口内不重复产生。
	cutoff := clock.Format2(clock.Now().Add(-30 * time.Minute))
	var n int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM alerts WHERE category=? AND device_no=? AND status='open' AND created_at>=?`,
		category, deviceNo, cutoff).Scan(&n)
	if n > 0 {
		return
	}
	_, err := a.DB.Exec(`INSERT INTO alerts(tenant_id,level,category,title,detail,device_no,status,created_at)
		VALUES(?,?,?,?,?,?, 'open', ?)`, tenantID, level, category, title, detail, deviceNo, now())
	if err != nil {
		a.logf("raise alert failed category=%s: %v", category, err)
	}
}

// listAlerts 查询告警列表。
func (a *App) listAlerts(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	where := " WHERE 1=1"
	var args []any
	if s.Role != "super" {
		where += " AND tenant_id=?"
		args = append(args, s.TenantID)
	}
	if st := strings.TrimSpace(r.URL.Query().Get("status")); st != "" {
		where += " AND status=?"
		args = append(args, st)
	}
	if lvl := strings.TrimSpace(r.URL.Query().Get("level")); lvl != "" {
		where += " AND level=?"
		args = append(args, lvl)
	}
	limit, offset := pageParams(r, 100, 500)
	q := `SELECT id,tenant_id,level,category,title,detail,device_no,status,created_at,acked_at,acked_by
		FROM alerts` + where + ` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tenantID, ackedBy int64
		var level, category, title, detail, deviceNo, status, created, ackedAt string
		if err = rows.Scan(&id, &tenantID, &level, &category, &title, &detail, &deviceNo, &status, &created, &ackedAt, &ackedBy); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "tenantId": tenantID, "level": level, "category": category,
			"title": title, "detail": detail, "deviceNo": deviceNo, "status": status,
			"createdAt": created, "ackedAt": ackedAt, "ackedBy": ackedBy,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// ackAlert 确认一条告警（标记为已处理）。
func (a *App) ackAlert(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	q := `UPDATE alerts SET status='acked',acked_at=?,acked_by=? WHERE id=?`
	args := []any{now(), s.UserID, id}
	if s.Role != "super" {
		q += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	res, err := a.DB.Exec(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		writeErr(w, fail(404, "告警不存在"))
		return
	}
	writeJSON(w, http.StatusOK, true)
}

// enqueueMessage 投递一条站内信。
//
// 与邮件通知（notifications）是两条独立通道：
// 邮件依赖 SMTP 配置且依赖用户填了邮箱，没配 SMTP 的站点等于没有通知；
// 站内信永远可用，H5 与 PC 都能直接看到。
func (a *App) enqueueMessage(tenantID, userID int64, title, body string) {
	if a.DB == nil || userID <= 0 {
		return
	}
	_, err := a.DB.Exec(`INSERT INTO messages(tenant_id,user_id,title,body,created_at) VALUES(?,?,?,?,?)`,
		tenantID, userID, title, body, now())
	if err != nil {
		a.logf("enqueue message failed user=%d: %v", userID, err)
	}
}

// listMessages 查询当前用户的站内信。
func (a *App) listMessages(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	// scopeWhere 是「我能看到哪些站内信」，
	// unreadWhere 在此基础上再叠加「只看未读」。
	//
	// 两者必须分开：未读总数是给导航栏红点用的，
	// 必须统计**全量未读**，而不是当前这一页里的未读。
	// 早期实现只在翻页结果里数 read_at=='' 的行，
	// 于是用户有 80 条未读时红点永远显示 50（正好一页），
	// 看起来像「消息读完了」—— 用户会彻底不再关心站内信。
	scopeWhere := " WHERE 1=1"
	var scopeArgs []any
	if s.Role == "user" {
		scopeWhere += ` AND m.user_id=?`
		scopeArgs = append(scopeArgs, s.UserID)
	} else if s.Role != "super" {
		// 管理员看本租户内的全部站内信。
		scopeWhere += ` AND m.tenant_id=?`
		scopeArgs = append(scopeArgs, s.TenantID)
	}
	where := scopeWhere
	args := append([]any{}, scopeArgs...)
	if only := strings.TrimSpace(r.URL.Query().Get("unread")); only == "1" {
		where += ` AND m.read_at=''`
	}
	// 未读总数（不受分页影响）。
	unread := 0
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM messages m`+scopeWhere+` AND m.read_at=''`,
		scopeArgs...).Scan(&unread); err != nil {
		writeErr(w, err)
		return
	}
	limit, offset := pageParams(r, 50, 200)
	q := `SELECT m.id,m.tenant_id,m.user_id,m.title,m.body,m.read_at,m.created_at,
		COALESCE(u.phone,''),COALESCE(u.name,'')
		FROM messages m LEFT JOIN users u ON u.id=m.user_id` + where + ` ORDER BY m.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tenantID, userID int64
		var title, body, readAt, created, phone, name string
		if err = rows.Scan(&id, &tenantID, &userID, &title, &body, &readAt, &created, &phone, &name); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "tenantId": tenantID, "userId": userID, "title": title, "body": body,
			"readAt": readAt, "createdAt": created, "phone": phone, "name": name,
			"read": readAt != "",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "unread": unread})
}

// countUnreadMessages 只返回未读条数，供导航栏红点轮询。
//
// 单独开一个接口而不是复用列表接口：红点每分钟轮询一次，
// 不该每次都把消息正文拉回来。
func (a *App) countUnreadMessages(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	where := " WHERE m.read_at=''"
	var args []any
	if s.Role == "user" {
		where += ` AND m.user_id=?`
		args = append(args, s.UserID)
	} else if s.Role != "super" {
		where += ` AND m.tenant_id=?`
		args = append(args, s.TenantID)
	}
	var unread int
	if err := a.DB.QueryRow(`SELECT COUNT(*) FROM messages m`+where, args...).Scan(&unread); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"unread": unread})
}

// markMessagesRead 标记站内信为已读。
func (a *App) markMessagesRead(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []int64 `json:"ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	if len(req.IDs) == 0 {
		// 不传 id 表示全部标记已读。
		if s.Role == "user" {
			_, _ = a.DB.Exec(`UPDATE messages SET read_at=? WHERE user_id=? AND read_at=''`, now(), s.UserID)
		} else if s.Role != "super" {
			_, _ = a.DB.Exec(`UPDATE messages SET read_at=? WHERE tenant_id=? AND read_at=''`, now(), s.TenantID)
		} else {
			_, _ = a.DB.Exec(`UPDATE messages SET read_at=? WHERE read_at=''`, now())
		}
		writeJSON(w, http.StatusOK, true)
		return
	}
	for _, id := range req.IDs {
		q := `UPDATE messages SET read_at=? WHERE id=? AND read_at=''`
		args := []any{now(), id}
		if s.Role == "user" {
			q += ` AND user_id=?`
			args = append(args, s.UserID)
		} else if s.Role != "super" {
			q += ` AND tenant_id=?`
			args = append(args, s.TenantID)
		}
		_, _ = a.DB.Exec(q, args...)
	}
	writeJSON(w, http.StatusOK, true)
}

// listDeviceCommands 查询设备指令记录。
//
// 早期实现里 device_commands 表只写不读 —— 运营发出去的指令有没有送达、
// 桩端回了什么结果，完全看不到。
func (a *App) listDeviceCommands(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	deviceNo := strings.TrimSpace(r.URL.Query().Get("deviceNo"))
	where := " WHERE 1=1"
	var args []any
	if deviceNo != "" {
		where += ` AND device_no=?`
		args = append(args, deviceNo)
	}
	if s.Role != "super" {
		// 桩号是全局唯一的，但运营只能看自己租户的桩。
		where += ` AND device_no IN (SELECT device_no FROM piles WHERE tenant_id=?)`
		args = append(args, s.TenantID)
	}
	limit, offset := pageParams(r, 100, 500)
	q := `SELECT id,device_no,gun_code,command,payload,trade_no,status,created_at,acked_at,expires_at
		FROM device_commands` + where + ` ORDER BY id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(q, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var deviceNo, gunCode, command, payload, tradeNo, status, created, acked, expires string
		if err = rows.Scan(&id, &deviceNo, &gunCode, &command, &payload, &tradeNo, &status, &created, &acked, &expires); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{
			"id": id, "deviceNo": deviceNo, "gunCode": gunCode, "command": command,
			"payload": payload, "tradeNo": tradeNo, "status": status,
			"createdAt": created, "ackedAt": acked, "expiresAt": expires,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// sendPileCommand 向指定桩下发远程指令。
//
// 支持的指令：
//   - REBOOT：远程重启（协议 0x92）；
//   - PARAM ：下发计费模型（协议 0x58）。
//
// 这两个能力在协议层早就实现了，但此前没有任何调用入口 ——
// 现场换参数、改费率只能到桩跟前用本地工具改。
func (a *App) sendPileCommand(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Command string `json:"command"`
	}
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	command := strings.ToUpper(strings.TrimSpace(req.Command))
	if command != "REBOOT" && command != "PARAM" {
		writeErr(w, fail(400, "只支持 REBOOT（远程重启）与 PARAM（下发计费模型）"))
		return
	}
	s := current(r)
	var deviceNo string
	var tenantID int64
	query := `SELECT device_no,tenant_id FROM piles WHERE id=?`
	args := []any{id}
	if s.Role != "super" {
		query += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	if err = a.DB.QueryRow(query, args...).Scan(&deviceNo, &tenantID); err != nil {
		writeErr(w, fail(404, "充电桩不存在"))
		return
	}
	if a.Sender == nil {
		writeErr(w, fail(503, "设备网关未就绪"))
		return
	}
	// SendCommand 内部会落库 device_commands 并在桩在线时立即下发，
	// 离线时留待桩上线补发（指令带有效期，过期不会执行）。
	ok := a.Sender.SendCommand(deviceNo, "", command, "")
	a.auditRequest(r, auditSettings, "pile:"+itoa64(id), "command="+command+" sent="+itoaBool(ok))
	writeJSON(w, http.StatusOK, map[string]any{
		"deviceNo": deviceNo, "command": command, "delivered": ok,
		"message": commandMessage(command, ok),
	})
}

// commandMessage 生成指令下发结果文案。
func commandMessage(command string, ok bool) string {
	if ok {
		if command == "REBOOT" {
			return "重启指令已下发"
		}
		return "计费模型已下发"
	}
	if command == "REBOOT" {
		return "桩当前不在线，重启指令已排队，将在桩恢复联网后下发（10 分钟内有效）"
	}
	return "桩当前不在线，计费模型指令已排队，将在桩恢复联网后下发（10 分钟内有效）"
}

// itoaBool 把 bool 转成 "1"/"0"。
func itoaBool(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// parseInt64Default 解析整数，失败返回默认值。
func parseInt64Default(s string, def int64) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return def
	}
	return v
}
