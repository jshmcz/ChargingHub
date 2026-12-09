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
	"fmt"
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

func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	code := 500
	msg := err.Error()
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
		_, _ = a.DB.Exec(`UPDATE sessions SET last_active=? WHERE token=?`, now(), token)
		next(w, r.WithContext(contextWith(r, s)))
	}
}

func contextWith(r *http.Request, s Session) context.Context {
	return context.WithValue(r.Context(), ctxSession, s)
}

func requireRoles(roles ...string) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			role := current(r).Role
			// 超管拥有全部权限;所见数据范围由各 list 接口按 role 自行放宽。
			if role == "super" {
				next(w, r)
				return
			}
			// operator 已并入 tenant_admin：历史 operator 账号按租户管理员对待。
			if role == "operator" {
				role = "tenant_admin"
			}
			for _, x := range roles {
				if role == x || (x == "operator" && role == "tenant_admin") {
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

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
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
