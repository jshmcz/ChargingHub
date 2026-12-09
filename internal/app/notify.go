package app

import (
	"crypto/tls"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"mime"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// smtpDialTimeout SMTP 连接与读写超时。
const smtpDialTimeout = 15 * time.Second

type notifyJob struct {
	ID       int64
	TenantID int64
	UserID   int64
	GunID    int64
	Event    string
	Subject  string
	Body     string
}

type smtpReq struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	From       string `json:"from"`
	Encryption string `json:"encryption"`
	Enabled    bool   `json:"enabled"`
}

// smtpTenantID 返回 SMTP 配置所属租户。租户管理员锁定本租户；超管必须显式指定租户，
// 避免把配置写到 tenant_id=0。配置按租户隔离，只对该租户的场站/桩通知生效。
func (a *App) smtpTenantID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	s := current(r)
	if s.Role != "super" {
		return s.TenantID, true
	}
	tenantID, _ := strconv.ParseInt(r.URL.Query().Get("tenantId"), 10, 64)
	if tenantID <= 0 {
		writeErr(w, fail(400, "平台超管需指定要配置的租户"))
		return 0, false
	}
	return tenantID, true
}

func (a *App) getSMTP(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.smtpTenantID(w, r)
	if !ok {
		return
	}
	var host, username, passwordEnc, from, encryption string
	var port int
	var enabled int
	err := a.DB.QueryRow(`SELECT host,port,username,password_enc,from_addr,encryption,enabled FROM smtp_configs WHERE tenant_id=?`,
		tenantID).Scan(&host, &port, &username, &passwordEnc, &from, &encryption, &enabled)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "port": 587, "encryption": "starttls"})
		return
	}
	masked := ""
	if passwordEnc != "" {
		masked = "******"
	}
	writeJSON(w, http.StatusOK, map[string]any{"host": host, "port": port, "username": username,
		"password": masked, "from": from, "encryption": encryption, "enabled": enabled == 1})
}

func (a *App) putSMTP(w http.ResponseWriter, r *http.Request) {
	tenantID, ok := a.smtpTenantID(w, r)
	if !ok {
		return
	}
	var req smtpReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Port <= 0 {
		req.Port = 587
	}
	if req.Encryption == "" {
		req.Encryption = "starttls"
	}
	if req.Encryption != "none" && req.Encryption != "ssl" && req.Encryption != "starttls" {
		writeErr(w, fail(400, "encryption 只能是 none / ssl / starttls"))
		return
	}
	enc := 0
	if req.Enabled {
		enc = 1
	}
	password := strings.TrimSpace(req.Password)
	if password == "******" || password == "" {
		_ = a.DB.QueryRow(`SELECT password_enc FROM smtp_configs WHERE tenant_id=?`, tenantID).Scan(&password)
	} else {
		password = a.encrypt(password)
	}
	_, err := a.DB.Exec(`INSERT INTO smtp_configs(tenant_id,host,port,username,password_enc,from_addr,encryption,enabled,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(tenant_id) DO UPDATE SET host=excluded.host,port=excluded.port,
		username=excluded.username,password_enc=excluded.password_enc,from_addr=excluded.from_addr,
		encryption=excluded.encryption,enabled=excluded.enabled,updated_at=excluded.updated_at`,
		tenantID, req.Host, req.Port, req.Username, password, req.From, req.Encryption, enc, now())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, true)
}

func (a *App) listNotifications(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	userID, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT n.id,n.event,n.subject,n.body,n.status,n.error,n.created_at,n.sent_at,u.phone,COALESCE(u.name,''),COALESCE(g.gun_code,'')
		FROM notifications n LEFT JOIN users u ON u.id=n.user_id LEFT JOIN guns g ON g.id=n.gun_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND n.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if s.Role == "user" {
		query += ` AND n.user_id=?`
		args = append(args, s.UserID)
	} else if userID > 0 {
		query += ` AND n.user_id=?`
		args = append(args, userID)
	}
	if clause, kargs := keywordClause(keyword, "u.name", "u.phone"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	query += ` ORDER BY n.id DESC LIMIT 300`
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var event, subject, body, status, errText, created, sent, phone, name, gunCode string
		if err = rows.Scan(&id, &event, &subject, &body, &status, &errText, &created, &sent, &phone, &name, &gunCode); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "event": event, "subject": subject, "body": body,
			"status": status, "error": errText, "createdAt": created, "sentAt": sent, "phone": phone,
			"name": name, "gunCode": gunCode})
	}
	writeJSON(w, http.StatusOK, out)
}

// enqueueNotify 入队通知。gunID 为可选参数（充电类通知传入），用于桩级通知开关判断。
func (a *App) enqueueNotify(tenantID, userID int64, event, subject, body string, gunID ...int64) {
	if a.notifyCh == nil {
		return
	}
	var gun int64
	if len(gunID) > 0 {
		gun = gunID[0]
	}
	res, err := a.DB.Exec(`INSERT INTO notifications(tenant_id,user_id,gun_id,event,subject,body,status,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		tenantID, userID, gun, event, subject, body, "queued", now())
	if err != nil {
		return
	}
	id, _ := res.LastInsertId()
	job := notifyJob{ID: id, TenantID: tenantID, UserID: userID, GunID: gun, Event: event, Subject: subject, Body: body}
	select {
	case a.notifyCh <- job:
	default:
		_, _ = a.DB.Exec(`UPDATE notifications SET status='dropped',error='队列已满' WHERE id=?`, id)
	}
}

func (a *App) RunNotifier(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case job := <-a.notifyCh:
			a.sendNotify(job)
		}
	}
}

func (a *App) sendNotify(job notifyJob) {
	var host, username, passwordEnc, from, encryption string
	var port, enabled int
	err := a.DB.QueryRow(`SELECT host,port,username,password_enc,from_addr,encryption,enabled FROM smtp_configs WHERE tenant_id=?`,
		job.TenantID).Scan(&host, &port, &username, &passwordEnc, &from, &encryption, &enabled)
	if err != nil || enabled == 0 {
		a.markNotify(job.ID, "disabled", "SMTP 未启用")
		return
	}
	// 桩级通知开关：充电类通知携带枪 ID，若所属桩关闭了通知则跳过发信。
	if job.GunID > 0 {
		var notifyEnabled int
		err = a.DB.QueryRow(`SELECT p.notify_enabled FROM piles p JOIN guns g ON g.pile_id=p.id WHERE g.id=?`, job.GunID).Scan(&notifyEnabled)
		if err == nil && notifyEnabled == 0 {
			a.markNotify(job.ID, "pile_disabled", "该充电枪所属桩已关闭邮件通知")
			return
		}
	}
	var email string
	if err = a.DB.QueryRow(`SELECT u.email FROM users u JOIN tenant_users tu ON tu.user_id=u.id
		WHERE u.id=? AND tu.tenant_id=? AND tu.status='active'`, job.UserID, job.TenantID).Scan(&email); err != nil || email == "" {
		a.markNotify(job.ID, "no_email", "用户未配置邮箱或不属于该租户")
		return
	}
	password := a.decrypt(passwordEnc)
	addr := host + ":" + strconv.Itoa(port)
	var client *smtp.Client
	// SMTP 连接必须带超时：DB 是单连接池（SetMaxOpenConns(1)），
	// 邮件服务器不可达时若无限等待，通知 goroutine 会一直占着唯一那条连接，
	// 整个服务随之不可用。
	dialer := &net.Dialer{Timeout: smtpDialTimeout}
	switch encryption {
	case "ssl":
		conn, terr := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if terr != nil {
			a.markNotify(job.ID, "failed", terr.Error())
			return
		}
		client, err = smtp.NewClient(conn, host)
	default:
		// 用带超时的 net.Dial 建立连接后再交给 smtp.NewClient：
		// smtp.Dial 内部用的是无超时的 net.Dial，服务器不可达时会长时间挂起，
		// 而 DB 是单连接池，那样会把整个服务拖死。
		rawConn, derr := dialer.Dial("tcp", addr)
		if derr != nil {
			a.markNotify(job.ID, "failed", derr.Error())
			return
		}
		client, err = smtp.NewClient(rawConn, host)
	}
	if err != nil {
		a.markNotify(job.ID, "failed", err.Error())
		return
	}
	defer client.Close()
	if encryption == "starttls" {
		if err = client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			a.markNotify(job.ID, "failed", err.Error())
			return
		}
	}
	if username != "" {
		if err = client.Auth(smtp.PlainAuth("", username, password, host)); err != nil {
			a.markNotify(job.ID, "failed", err.Error())
			return
		}
	}
	// 邮件头必须过滤 CR/LF：租户可配置 from，若不校验就能注入
	// "a@b.com\r\nBcc: victim@x.com"，让平台向任意地址盲发邮件。
	from = sanitizeMailHeader(from)
	email = sanitizeMailHeader(email)
	if from == "" || email == "" {
		a.markNotify(job.ID, "failed", "发件人或收件人地址不合法")
		return
	}
	if err = client.Mail(from); err != nil {
		a.markNotify(job.ID, "failed", err.Error())
		return
	}
	if err = client.Rcpt(email); err != nil {
		a.markNotify(job.ID, "failed", err.Error())
		return
	}
	wc, err := client.Data()
	if err != nil {
		a.markNotify(job.ID, "failed", err.Error())
		return
	}
	msg := "From: " + from + "\r\nTo: " + email + "\r\nSubject: " + mime.QEncoding.Encode("utf-8", sanitizeMailHeader(job.Subject)) +
		"\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + job.Body + "\r\n"
	if _, err = wc.Write([]byte(msg)); err != nil {
		_ = wc.Close()
		a.markNotify(job.ID, "failed", err.Error())
		return
	}
	if err = wc.Close(); err != nil {
		a.markNotify(job.ID, "failed", err.Error())
		return
	}
	_ = client.Quit()
	a.markNotify(job.ID, "sent", "")
}

func (a *App) markNotify(id int64, status, errText string) {
	_, _ = a.DB.Exec(`UPDATE notifications SET status=?,error=?,sent_at=? WHERE id=?`,
		status, errText, clock.NowString(), id)
}

// sanitizeMailHeader 去掉邮件头里的 CR/LF 与控制字符，防止邮件头注入。
// 租户可配置 SMTP 发件人地址，若不校验就能通过换行追加 Bcc/Cc 等头，
// 让平台向任意地址发送邮件。
func sanitizeMailHeader(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		if r == '\r' || r == '\n' || r == 0 {
			continue
		}
		if r < 0x20 && r != '\t' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
