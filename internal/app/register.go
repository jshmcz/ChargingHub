package app

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// 用户自助注册 + 验证码 + 找回密码。
//
// 为什么必须有（P1-11 的正面解法）：
// 收紧「租户管理员不能拉已有账号进租户」之后，多租户场景里
// 「同一个人既是 A 租户的用户、又想用 B 租户」就需要一条
// **用户自己发起**的路径 —— 用户能证明手机号是自己的，
// 运营与攻击者都不能。
//
// 验证码怎么送达：
// 本系统没有短信网关（现场私有化部署通常接不到），
// 因此采用「平台超管签发验证码 → 线下转告用户」的方式：
//   - 签发接口 /api/register/code、/api/password/reset/code **仅超管可调用**；
//   - 签发结果只回给超管，不进入任何公开响应；
//   - 用户凭手机号 + 验证码自行完成注册或改密。
//
// 为什么不把签发接口开放给租户管理员：
// 口令哈希在全局主档里，若租户管理员能为任意手机号签发改密验证码，
// 就能改掉**别的租户**用户的口令 —— 等于绕过租户隔离拿到别人账号。
// 租户管理员改自己租户用户的口令走 /api/users/{id}/password（已有边界检查）。
//
// 安全要点：
//   - 验证码只存 SHA-256 哈希，库被拖走也无法直接使用；
//   - 单次验证码有效期 10 分钟，最多尝试 5 次；
//   - 同一手机号 60 秒内只能签发一次（防轰炸）；
//   - 注册只创建全局账号，不建立租户关联 —— 仍需运营在后台开通，
//     避免「任何人注册就能在任意租户凭空获得充电额度」。

// vcodePurposeRegister 注册验证码。
const vcodePurposeRegister = "register"

// vcodePurposeReset 找回密码验证码。
const vcodePurposeReset = "reset"

// vcodeTTL 验证码有效期（分钟）。
const vcodeTTL = 10

// vcodeMaxAttempts 验证码最大尝试次数。
const vcodeMaxAttempts = 5

// vcodeResendSeconds 同一手机号的重发间隔（秒）。
const vcodeResendSeconds = 60

// requestRegisterCode 签发注册验证码（仅超管）。
func (a *App) requestRegisterCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone string `json:"phone"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	phone := strings.TrimSpace(req.Phone)
	if !validPhone(phone) {
		writeErr(w, fail(400, "手机号格式不正确"))
		return
	}
	// 已注册的账号不需要再注册。
	var n int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE phone=?`, phone).Scan(&n)
	if n > 0 {
		writeErr(w, fail(409, "该手机号已注册，请让用户直接登录或走找回密码"))
		return
	}
	code, err := a.issueVerificationCode(phone, vcodePurposeRegister)
	if err != nil {
		writeErr(w, err)
		return
	}
	a.logf("register code issued phone=%s purpose=%s", maskPhone(phone), vcodePurposeRegister)
	writeJSON(w, http.StatusOK, map[string]any{
		"phone": maskPhone(phone), "code": code,
		"expiresInMinutes": vcodeTTL,
		"message":          "请将验证码线下转告用户，由其自行完成注册",
	})
}

// register 用户自助注册。
//
// 注册只创建全局账号，不建立租户关联 —— 用户注册后需要运营在后台
// 开通（充值/建档）才能使用。这样「自助注册」不会变成
// 「任何人都能在任意租户凭空获得充电额度」。
func (a *App) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
		Code     string `json:"code"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	phone := strings.TrimSpace(req.Phone)
	if !validPhone(phone) {
		writeErr(w, fail(400, "手机号格式不正确"))
		return
	}
	if err := validatePasswordStrength(req.Password); err != nil {
		writeErr(w, err)
		return
	}
	if !a.consumeVerificationCode(phone, vcodePurposeRegister, req.Code) {
		writeErr(w, fail(400, "验证码无效或已过期"))
		return
	}
	// 已注册的账号不能重复注册 —— 防止用注册接口覆盖别人的口令。
	var existing int64
	err := a.DB.QueryRow(`SELECT id FROM users WHERE phone=?`, phone).Scan(&existing)
	if err == nil {
		writeErr(w, fail(409, "该手机号已注册，请直接登录或使用找回密码"))
		return
	}
	if err != sql.ErrNoRows {
		writeErr(w, err)
		return
	}
	hash, herr := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if herr != nil {
		writeErr(w, herr)
		return
	}
	res, ierr := a.DB.Exec(`INSERT INTO users(phone,email,password_hash,name,role,status,self_registered,created_at) VALUES(?,?,?,?,?,?,1,?)`,
		phone, "", string(hash), strings.TrimSpace(req.Name), "user", "active", now())
	if ierr != nil {
		writeErr(w, ierr)
		return
	}
	id, _ := res.LastInsertId()
	a.logf("user registered id=%d phone=%s", id, maskPhone(phone))
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "phone": phone,
		"message": "注册成功，请联系场站运营人员开通充值与使用",
	})
}

// requestResetCode 签发找回密码验证码（仅超管）。
func (a *App) requestResetCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone string `json:"phone"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	phone := strings.TrimSpace(req.Phone)
	if !validPhone(phone) {
		writeErr(w, fail(400, "手机号格式不正确"))
		return
	}
	// 手机号不存在时也要签发成功并给出同样的响应结构，
	// 避免超管用这个接口枚举已注册手机号（虽然只有超管能调，
	// 但枚举能力本身不该存在，超管账号也可能被撞库拿到）。
	var n int
	_ = a.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE phone=?`, phone).Scan(&n)
	code, err := a.issueVerificationCode(phone, vcodePurposeReset)
	if err != nil {
		writeErr(w, err)
		return
	}
	a.logf("reset code issued phone=%s exists=%d", maskPhone(phone), n)
	writeJSON(w, http.StatusOK, map[string]any{
		"phone": maskPhone(phone), "code": code,
		"expiresInMinutes": vcodeTTL,
		"message":          "请将验证码线下转告用户，由其自行重置密码",
	})
}

// resetPasswordByCode 用验证码重置密码。
func (a *App) resetPasswordByCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone       string `json:"phone"`
		Password    string `json:"password"`
		Code        string `json:"code"`
		NewPassword string `json:"newPassword"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	phone := strings.TrimSpace(req.Phone)
	newPwd := req.NewPassword
	if newPwd == "" {
		newPwd = req.Password
	}
	if !validPhone(phone) {
		writeErr(w, fail(400, "手机号格式不正确"))
		return
	}
	if err := validatePasswordStrength(newPwd); err != nil {
		writeErr(w, err)
		return
	}
	if !a.consumeVerificationCode(phone, vcodePurposeReset, req.Code) {
		writeErr(w, fail(400, "验证码无效或已过期"))
		return
	}
	var id int64
	if err := a.DB.QueryRow(`SELECT id FROM users WHERE phone=?`, phone).Scan(&id); err != nil {
		// 同样回「验证码无效」，不泄露手机号是否注册。
		writeErr(w, fail(400, "验证码无效或已过期"))
		return
	}
	hash, herr := bcrypt.GenerateFromPassword([]byte(newPwd), bcrypt.DefaultCost)
	if herr != nil {
		writeErr(w, herr)
		return
	}
	if _, err := a.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(hash), id); err != nil {
		writeErr(w, err)
		return
	}
	// 改密后所有会话失效，防止旧会话继续可用。
	_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
	a.logf("password reset by code user=%d phone=%s", id, maskPhone(phone))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "密码已重置，请重新登录"})
}

// issueVerificationCode 生成并保存验证码，返回明文（仅供签发方转告）。
func (a *App) issueVerificationCode(phone, purpose string) (string, error) {
	// 重发间隔：60 秒内不给第二个码，防止有人拿接口反复轰炸。
	var last string
	_ = a.DB.QueryRow(`SELECT created_at FROM verification_codes WHERE phone=? AND purpose=? ORDER BY id DESC LIMIT 1`,
		phone, purpose).Scan(&last)
	if last != "" {
		if t, err := time.Parse(time.RFC3339, last); err == nil {
			if time.Since(t) < time.Duration(vcodeResendSeconds)*time.Second {
				return "", fail(429, "验证码签发过于频繁，请稍后再试")
			}
		}
	}
	// 6 位数字验证码。
	code := strconv.Itoa(randomInt(100000, 999999))
	hash := sha256.Sum256([]byte(phone + ":" + purpose + ":" + code))
	expires := clock.Format2(clock.Now().Add(vcodeTTL * time.Minute))
	// 清理该手机号同用途的旧验证码，保证只有一个有效。
	_, _ = a.DB.Exec(`DELETE FROM verification_codes WHERE phone=? AND purpose=?`, phone, purpose)
	if _, err := a.DB.Exec(`INSERT INTO verification_codes(phone,code_hash,purpose,attempts,expires_at,created_at)
		VALUES(?,?,?,0,?,?)`, phone, hex.EncodeToString(hash[:]), purpose, expires, now()); err != nil {
		return "", err
	}
	return code, nil
}

// consumeVerificationCode 校验并消费验证码。
func (a *App) consumeVerificationCode(phone, purpose, code string) bool {
	code = strings.TrimSpace(code)
	if code == "" {
		return false
	}
	var id int64
	var hash string
	var attempts int
	var expires string
	err := a.DB.QueryRow(`SELECT id,code_hash,attempts,expires_at FROM verification_codes
		WHERE phone=? AND purpose=? ORDER BY id DESC LIMIT 1`, phone, purpose).Scan(&id, &hash, &attempts, &expires)
	if err != nil {
		return false
	}
	if attempts >= vcodeMaxAttempts {
		// 试错次数用尽，验证码作废。
		_, _ = a.DB.Exec(`DELETE FROM verification_codes WHERE id=?`, id)
		return false
	}
	if expires != "" {
		if t, perr := time.Parse(time.RFC3339, expires); perr == nil && time.Now().After(t) {
			_, _ = a.DB.Exec(`DELETE FROM verification_codes WHERE id=?`, id)
			return false
		}
	}
	want := sha256.Sum256([]byte(phone + ":" + purpose + ":" + code))
	if hex.EncodeToString(want[:]) != hash {
		// 记一次失败。
		_, _ = a.DB.Exec(`UPDATE verification_codes SET attempts=attempts+1 WHERE id=?`, id)
		return false
	}
	// 一次性使用。
	_, _ = a.DB.Exec(`DELETE FROM verification_codes WHERE id=?`, id)
	return true
}

// validPhone 校验手机号格式（11 位、以 1 开头）。
func validPhone(phone string) bool {
	if len(phone) != 11 || phone[0] != '1' {
		return false
	}
	for i := 0; i < len(phone); i++ {
		if phone[i] < '0' || phone[i] > '9' {
			return false
		}
	}
	return true
}

// maskPhone 手机号脱敏（138****8000），用于日志。
func maskPhone(phone string) string {
	if len(phone) != 11 {
		return "***"
	}
	return phone[:3] + "****" + phone[7:]
}

// randomInt 返回 [min, max] 范围内的随机整数。
//
// crypto/rand 失败时返回 min（宁可给一个固定值，也不要用时间戳伪随机 ——
// 伪随机的验证码可以被预测）。
func randomInt(min, max int) int {
	span := max - min + 1
	if span <= 0 {
		return min
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return min
	}
	v := int(uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]))
	return min + v%span
}
