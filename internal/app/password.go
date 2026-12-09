package app

import (
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// 密码相关接口。
//
// 系统此前完全没有修改密码的入口：种子超管口令 admin/admin123 写在代码里，
// 任何能访问端口的人都能以超管身份登录，而超管又无法在系统内改掉这个口令
// （只能手工改 SQLite 文件）。这里补上：
//   - PUT /api/me/password        当前登录用户自助改密（需校验旧口令）
//   - POST /api/users/{id}/password 超管重置指定用户口令

type changePasswordReq struct {
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

type resetPasswordReq struct {
	NewPassword string `json:"newPassword"`
}

// minPasswordLength 口令最小长度。
const minPasswordLength = 8

// weakPasswords 常见弱口令（比对时统一转小写）。
//
// 这些口令在任何租户、任何系统里都是第一批被字典爆破命中的，
// 因此无论从哪条路径设置都必须拒绝 —— 只要有一条路径放过，
// 攻击者就会走那条路径。
var weakPasswords = map[string]bool{
	"admin123": true, "admin1234": true, "adminadmin": true, "administrator": true,
	"password": true, "password1": true, "password123": true, "passw0rd": true,
	"123456": true, "1234567": true, "12345678": true, "123456789": true, "1234567890": true,
	"111111": true, "11111111": true, "000000": true, "00000000": true,
	"abc123": true, "abc12345": true, "a123456": true, "qwerty": true, "qwerty123": true,
	"letmein": true, "welcome": true, "welcome1": true, "iloveyou": true,
	"admin@123": true, "root": true, "root123": true, "test": true, "test123": true,
	"guest": true, "guest123": true, "user": true, "user123": true,
	"chg123456": true, "charging": true, "charging123": true, "lunatv123": true,
}

// validatePasswordStrength 校验口令强度，失败时返回带 400 状态码的业务错误。
//
// 本函数是**所有**设置口令路径的唯一入口：
//   - 登录态自助改密（changePassword）
//   - 管理员重置口令（resetPassword）
//   - 创建充电用户（createUser）
//   - 创建租户并设置管理员初始口令（createTenant）
//
// 早期实现只在改密/重置两条路径调用，创建路径完全绕过 ——
// 于是「新建的账号」用的是运营随手敲的弱口令，
// 而「改过的账号」才是强口令，安全性取决于用户走哪条路，这没有意义。
func validatePasswordStrength(pwd string) error {
	if msg := passwordStrengthError(pwd); msg != "" {
		return fail(400, msg)
	}
	return nil
}

// passwordStrengthError 返回口令不合规的原因；口令合规时返回空串。
//
// 与 validatePasswordStrength 的区别：后者返回带 HTTP 状态码的 apiError（供接口用），
// 本函数返回纯文本原因（供启动流程用 —— 启动阶段没有 HTTP 响应，
// 需要自己拼错误信息并终止启动）。
func passwordStrengthError(pwd string) string {
	pwd = strings.TrimSpace(pwd)
	if pwd == "" {
		return "密码不能为空"
	}
	if len(pwd) < minPasswordLength {
		return "密码长度至少 " + itoa(minPasswordLength) + " 位"
	}
	if weakPasswords[strings.ToLower(pwd)] {
		return "密码过于简单，请更换"
	}
	// 纯数字/纯字母的口令在字典爆破里几乎与常见弱口令同级。
	// 要求至少包含两类字符（数字、字母、符号中的任意两类），
	// 可以在不强制用户记复杂组合的前提下把口令空间拉到可用量级。
	hasLetter, hasDigit, hasSymbol := false, false, false
	for _, c := range pwd {
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
			hasLetter = true
		default:
			hasSymbol = true
		}
	}
	classes := 0
	for _, ok := range []bool{hasLetter, hasDigit, hasSymbol} {
		if ok {
			classes++
		}
	}
	if classes < 2 {
		return "密码需至少包含字母、数字、符号中的两类"
	}
	return ""
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// changePassword 修改当前登录用户的口令。
// 必须校验旧口令，且改密后踢掉该用户全部会话（防止旧凭据继续可用）。
func (a *App) changePassword(w http.ResponseWriter, r *http.Request) {
	var req changePasswordReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := validatePasswordStrength(req.NewPassword); err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	var hash string
	if err := a.DB.QueryRow(`SELECT password_hash FROM users WHERE id=?`, s.UserID).Scan(&hash); err != nil {
		writeErr(w, fail(404, "用户不存在"))
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(req.OldPassword)) != nil {
		writeErr(w, fail(400, "原密码不正确"))
		return
	}
	newHash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err = a.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(newHash), s.UserID); err != nil {
		writeErr(w, err)
		return
	}
	// 改密后所有旧会话失效，用户需要重新登录。
	_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, s.UserID)
	a.logf("password changed for user=%d role=%s", s.UserID, s.Role)
	a.auditRequest(r, auditPassword, "user:"+itoa64(s.UserID), "self service")
	writeJSON(w, http.StatusOK, true)
}

// resetPassword 由平台超管或租户管理员重置指定用户的口令。
// 用于管理员忘记口令或首次给租户管理员分发账号。
//
// 权限边界（重要）：
// 口令哈希存放在全局主档 users 表里，而用户与租户是多对多关系
// （同一手机号可以同时属于多个租户，登录时再选择进入哪个租户）。
// 因此「重置口令」实际改的是这个人的全局口令：
//   - 超管：可重置任意用户的口令。
//   - 租户管理员：只能重置「本租户关联、且未关联其它租户」的用户。
//     若允许重置跨租户用户，租户 A 的管理员就能拿到该用户在租户 B 的登录凭证，
//     等于绕过租户隔离。
//   - 任何情况下都禁止重置全局角色为 super 的账号，避免通过口令重置接管平台。
func (a *App) resetPassword(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req resetPasswordReq
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err = validatePasswordStrength(req.NewPassword); err != nil {
		writeErr(w, err)
		return
	}
	// 目标用户必须存在，并取出其全局角色。
	var globalRole string
	if err = a.DB.QueryRow(`SELECT role FROM users WHERE id=?`, id).Scan(&globalRole); err != nil {
		writeErr(w, fail(404, "用户不存在"))
		return
	}
	s := current(r)
	if s.Role != "super" {
		if globalRole == "super" {
			writeErr(w, fail(403, "无权重置平台超管口令"))
			return
		}
		// 必须与本租户有关联，否则无权操作。
		var linked int64
		if err = a.DB.QueryRow(`SELECT id FROM tenant_users WHERE user_id=? AND tenant_id=?`, id, s.TenantID).Scan(&linked); err != nil {
			writeErr(w, fail(404, "用户不存在"))
			return
		}
		// 跨租户用户拒绝：口令是全局的，改了会影响其它租户。
		var otherTenants int
		_ = a.DB.QueryRow(`SELECT COUNT(*) FROM tenant_users WHERE user_id=? AND tenant_id<>?`, id, s.TenantID).Scan(&otherTenants)
		if otherTenants > 0 {
			writeErr(w, fail(403, "该账号同时关联其它租户，口令为全局信息，请联系平台超管重置"))
			return
		}
	}
	newHash, herr := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if herr != nil {
		writeErr(w, herr)
		return
	}
	if _, err = a.DB.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(newHash), id); err != nil {
		writeErr(w, err)
		return
	}
	if s.Role == "super" {
		_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
	} else {
		// 只踢掉本租户的会话，不影响该用户在其他租户的登录态。
		_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id=? AND tenant_id=?`, id, s.TenantID)
	}
	a.logf("password reset for user=%d by role=%s tenant=%d", id, s.Role, s.TenantID)
	a.auditRequest(r, auditPasswordReset, "user:"+itoa64(id), "by role="+s.Role)
	writeJSON(w, http.StatusOK, true)
}
