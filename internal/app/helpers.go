package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jshmcz/ChargingHub/internal/config"
)

type CommandSender interface {
	SendCommand(deviceNo string, gunCode string, command string, payload string) bool
}

type App struct {
	DB       *sql.DB
	Cfg      config.Config
	mu       sync.Mutex
	notifyCh chan notifyJob
	Sender   CommandSender
	warned   map[int64]time.Time
}

func New(db *sql.DB, cfg config.Config) *App {
	return &App{
		DB:       db,
		Cfg:      cfg,
		notifyCh: make(chan notifyJob, 200),
		warned:   map[int64]time.Time{},
	}
}

func (a *App) SetSender(s CommandSender) {
	a.Sender = s
}

type ctxKey string

const ctxSession ctxKey = "session"

// ctxRequestID 是请求 ID 的 context 键。
const ctxRequestID ctxKey = "request_id"

// contextWithRequestID 把请求 ID 放进 context，供日志与审计使用。
func contextWithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ctxRequestID, id)
}

// requestIDOf 从 context 取请求 ID；没有时返回空串。
func requestIDOf(ctx context.Context) string {
	v, _ := ctx.Value(ctxRequestID).(string)
	return v
}

type Session struct {
	Token        string
	UserID       int64
	TenantID     int64
	TenantUserID int64
	Role         string
	DeviceID     string
}

type apiError struct {
	code int
	msg  string
}

func (e apiError) Error() string { return e.msg }

func fail(code int, msg string) error { return apiError{code: code, msg: msg} }

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "ok", "data": data})
}

// writeErr 输出错误响应。
//
// 脱敏要求（P1-24）：
// 内部错误**不得原样回显**。SQLite 的错误文本里带表名、列名、约束名甚至
// 磁盘路径（"no such table: wallet_ledgers"、"UNIQUE constraint failed:
// users.email"、"disk I/O error"），回显给客户端等于给攻击者送一份
// 数据库结构说明书。早期实现是 msg := err.Error() 直接吐出去，
// 任何一处忘记包成 apiError 就会泄漏。
//
// 现在的规则：
//   - apiError（业务错误）：原样返回，这是我们自己写的文案；
//   - sql.ErrNoRows：转成 404「记录不存在」；
//   - 其它一切错误：写进日志，对外只回「服务器内部错误」。
func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := 500
	msg := "服务器内部错误"
	var ae apiError
	if errors.As(err, &ae) {
		code = ae.code
		msg = ae.msg
		// 429 是登录限流的标准状态码，必须原样透出，
		// 否则前端拿到的会是 400，语义与监控告警都会失真。
		if code == 401 || code == 403 || code == 404 || code == 409 || code == 429 {
			status = code
		} else {
			status = http.StatusBadRequest
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		code = 404
		status = http.StatusNotFound
		msg = "记录不存在"
	} else {
		// 内部错误：完整信息只进日志。
		appLog.Printf("internal error: %v", err)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg, "data": nil})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return fail(400, "请求格式错误")
	}
	return nil
}

func current(r *http.Request) Session {
	v, _ := r.Context().Value(ctxSession).(Session)
	return v
}

// pendingSend 描述一条需要在**释放业务锁之后**才下发的设备指令。
//
// 为什么必须挪出锁外：
// a.mu 是全局互斥锁，串行化「查枪是否忙 → 预扣 → 建单 → 改枪状态」这段
// 临界区，避免两个并发请求同时占用同一把枪。但 SendCommand 内部会：
//   - 落库 device_commands（走同一个 SQLite 单连接池）；
//   - 向桩端 TCP 写帧，写超时 10 秒。
// 桩端不读取时，这 10 秒里**整个平台的写操作全部排队** ——
// 一台桩拔网线，所有用户都点不动「开始充电」。
//
// 所以：临界区里只做 DB 事务，指令下发放到解锁之后。
type pendingSend struct {
	deviceNo string
	gunCode  string
	command  string
	payload  string
}

// sendPending 在**不持有 a.mu** 的前提下下发设备指令。
// 允许为 nil（本次没有需要下发的指令）。
func (a *App) sendPending(p *pendingSend) {
	if p == nil || a.Sender == nil {
		return
	}
	a.Sender.SendCommand(p.deviceNo, p.gunCode, p.command, p.payload)
}

func (a *App) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			writeErr(w, fail(401, "未登录"))
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		var s Session
		err := a.DB.QueryRow(`SELECT token,user_id,tenant_id,tenant_user_id,role,device_id FROM sessions WHERE token=? AND expires_at>?`,
			token, now()).Scan(&s.Token, &s.UserID, &s.TenantID, &s.TenantUserID, &s.Role, &s.DeviceID)
		if err != nil {
			writeErr(w, fail(401, "登录已失效，请重新登录"))
			return
		}
		// 会话二次校验（P1-14）：角色与租户状态在登录时被固化进会话，
		// 此后即使管理员在后台改了用户的角色、停用了用户或停用了租户，
		// 该会话仍然持有旧权限继续操作 —— 直到会话自然过期（7 天）。
		//
		// 这里每次请求都重新读一次当前状态，不一致就立刻让会话失效。
		// 代价是每次请求多一次极轻量的主键/索引查询；
		// 收益是「停用」这个运营动作立刻生效，而不是 7 天后才生效。
		fresh, verr := a.validateSession(s)
		if verr != nil {
			var ae apiError
			if errors.As(verr, &ae) {
				// 业务性拒绝（例如租户停服）：**保留**会话。
				// 租户恢复 active 后该会话立即可用；删掉会话只会让
				// 用户白白重登一次却仍然被拒。
				writeErr(w, ae)
				return
			}
			// 会话本身失效：删除并要求重新登录。
			_, _ = a.DB.Exec(`DELETE FROM sessions WHERE token=?`, token)
			writeErr(w, fail(401, "账号状态已变更，请重新登录"))
			return
		}
		s = fresh
		_, _ = a.DB.Exec(`UPDATE sessions SET last_active=? WHERE token=?`, now(), token)
		next(w, r.WithContext(contextWith(r, s)))
	}
}

// validateSession 重新校验会话绑定的账号状态，返回最新的会话信息。
//
// 返回值：
//   - err == nil：会话有效，s 为刷新后的会话；
//   - err 是 apiError：业务性拒绝（如租户停服），调用方应原样返回，
//     并**保留**会话 —— 状态恢复后立即可用；
//   - err 是普通 error：会话已失效（账号被停用/降级/解绑），调用方应
//     删除会话并要求重新登录。
//
// 校验项：
//   - users.status 必须仍是 active（被停用的账号立刻踢下线）；
//   - users.role 必须仍是 super（超管被降级后立即失效）；
//   - 非超管：tenant_users 关联必须仍在、状态 active、角色未变；
//   - 非超管：所属租户必须仍是 active（租户停服立刻生效）。
func (a *App) validateSession(s Session) (Session, error) {
	var userStatus, userRole string
	if err := a.DB.QueryRow(`SELECT status,role FROM users WHERE id=?`, s.UserID).Scan(&userStatus, &userRole); err != nil {
		return s, err
	}
	if userStatus != "active" {
		return s, fail(401, "账号已停用，请联系管理员")
	}
	if s.Role == "super" {
		if userRole != "super" {
			return s, fail(401, "权限已变更，请重新登录")
		}
		return s, nil
	}
	// 非超管：角色取自 tenant_users（租户内的角色），全局 role 只是标记。
	var linkRole, linkStatus string
	err := a.DB.QueryRow(`SELECT role,status FROM tenant_users WHERE id=? AND tenant_id=? AND user_id=?`,
		s.TenantUserID, s.TenantID, s.UserID).Scan(&linkRole, &linkStatus)
	if err != nil {
		return s, err
	}
	if linkStatus != "active" {
		return s, fail(403, "账号已停用，请联系管理员")
	}
	if linkRole != s.Role {
		// 角色被改了：让旧会话失效，用户重新登录拿到新角色。
		return s, fail(401, "权限已变更，请重新登录")
	}
	// 租户停服：立刻生效。会话保留（租户恢复后立即可用）。
	if err = a.tenantActive(s.TenantID); err != nil {
		return s, err
	}
	return s, nil
}

func contextWith(r *http.Request, s Session) context.Context {
	return context.WithValue(r.Context(), ctxSession, s)
}

// requireRoles 校验会话角色是否在允许列表内。
//
// operator 与 tenant_admin 的关系（P1-20）：
// 早期实现在这里把 operator **无条件**归一成 tenant_admin，于是
// requireRoles("tenant_admin") 这个门禁对 operator 完全失效 ——
// operator 能充值、能退款、能改 SMTP，与「前端隐藏按钮 + 文档写
// operator 无退款权限」三方矛盾。真实后果是：现场为了「让值班的人
// 能给用户充值」而发的操作员账号，等于发了半把资金钥匙。
//
// 现在 operator 是一个**真正独立的角色**，权限边界如下：
//
//	允许：查看数据（钱包/流水/订单/报表）、管场站/桩/枪、删场站删桩、
//	      批量导入桩、手动结算订单、下发设备指令、开通/维护租户内用户；
//	禁止：充值、退款、退单、订单退款、修改 SMTP 配置、管理租户、
//	      查看审计日志、修改平台配置。
//
// 「手动结算」归 operator 是刻意的：结算金额按订单冻结的费率快照算出，
// 运营不能自选金额；能改金额的退款/退单只给 tenant_admin 与 super。
//
// 超管拥有全部权限；各 list 接口按 role 自行放宽数据范围。
func requireRoles(roles ...string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			role := current(r).Role
			// 超管拥有全部权限;所见数据范围由各 list 接口按 role 自行放宽。
			if role == "super" {
				next(w, r)
				return
			}
			for _, x := range roles {
				if role == x {
					next(w, r)
					return
				}
			}
			writeErr(w, fail(403, "无权限"))
		}
	}
}

// scopeTenant 返回写操作应落到的租户 ID。
// 普通角色锁定在会话租户；超管需显式指定租户，避免误写入 tenant 0。
func scopeTenant(r *http.Request, requested int64) (int64, error) {
	s := current(r)
	if s.Role != "super" {
		return s.TenantID, nil
	}
	if requested <= 0 {
		return 0, fail(400, "超管操作需指定所属租户")
	}
	return requested, nil
}

// tenantActive 校验租户是否处于可服务状态。
//
// tenants.status 此前只被写不被读：租户被停用（欠费停服、合同到期）后，
// 该租户的用户照常登录、照常开充，运营的停用动作形同虚设。
// 这里补上读取与拦截，登录与开充两条路径都会用到。
func (a *App) tenantActive(tenantID int64) error {
	if tenantID <= 0 {
		return nil // 超管无租户上下文
	}
	var status string
	err := a.DB.QueryRow(`SELECT status FROM tenants WHERE id=?`, tenantID).Scan(&status)
	if err == sql.ErrNoRows {
		return fail(404, "租户不存在")
	}
	if err != nil {
		return err
	}
	if status != "active" {
		return fail(409, "租户已停用，无法使用充电服务")
	}
	return nil
}

// keywordClause 生成用户姓名/手机号等字段的模糊匹配条件。
// cols 为已带表别名的列名或表达式，例如 u.name、COALESCE(t.name,”)。
func keywordClause(keyword string, cols ...string) (string, []any) {
	kw := strings.TrimSpace(keyword)
	if kw == "" || len(cols) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(cols))
	args := make([]any, 0, len(cols))
	like := "%" + kw + "%"
	for _, col := range cols {
		parts = append(parts, col+` LIKE ?`)
		args = append(args, like)
	}
	return ` AND (` + strings.Join(parts, ` OR `) + `)`, args
}

func pathID(r *http.Request, name string) (int64, error) {
	v := r.PathValue(name)
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, fail(400, "ID 参数错误")
	}
	return id, nil
}

// randomHex 生成 n 字节的随机十六进制串。
//
// 为什么不能用时间戳兜底（P2）：
// 早期实现在 crypto/rand 失败时退化为 fmt.Sprintf("%d", time.Now().UnixNano())。
// 这看起来只是个「几乎不会发生」的兜底，但它用在**会话令牌**与**二维码令牌**上：
// 纳秒时间戳是可预测的（攻击者只要大致知道服务启动时间就能枚举），
// 一旦 crypto/rand 因为容器熵源异常而失败，所有新发的会话令牌与
// 二维码令牌就全部变成可预测值 —— 这是一条静默的、会话可被劫持的路径。
//
// 现在改为：crypto/rand 失败时再试一次；仍然失败就返回空串，
// 由调用方拒绝这次操作（发不出令牌比发出可预测的令牌安全得多）。
func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// 第二次尝试：偶发的系统熵池未就绪在刚启动时会出现。
		if _, err2 := rand.Read(b); err2 != nil {
			appLog.Printf("random source unavailable, refusing to generate %d-byte token: %v", n, err)
			return ""
		}
	}
	return hex.EncodeToString(b)
}

func (a *App) cipher() (cipher.AEAD, error) {
	key := sha256.Sum256([]byte(a.Cfg.SecretKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (a *App) encrypt(plain string) string {
	if plain == "" {
		return ""
	}
	g, err := a.cipher()
	if err != nil {
		return ""
	}
	nonce := make([]byte, g.NonceSize())
	_, _ = rand.Read(nonce)
	out := g.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(out)
}

func (a *App) decrypt(encoded string) string {
	if encoded == "" {
		return ""
	}
	g, err := a.cipher()
	if err != nil {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) < g.NonceSize() {
		return ""
	}
	plain, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
	if err != nil {
		return ""
	}
	return string(plain)
}

func nextStartTime(hhmm string) time.Time {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	if loc == nil {
		loc = time.Local
	}
	parts := strings.Split(hhmm, ":")
	hour, min := 22, 0
	if len(parts) == 2 {
		if h, err := strconv.Atoi(parts[0]); err == nil && h >= 0 && h <= 23 {
			hour = h
		}
		if m, err := strconv.Atoi(parts[1]); err == nil && m >= 0 && m <= 59 {
			min = m
		}
	}
	now := time.Now().In(loc)
	t := time.Date(now.Year(), now.Month(), now.Day(), hour, min, 0, 0, loc)
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}
