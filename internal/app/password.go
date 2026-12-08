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
const minPasswordLength = 6

// validatePasswordStrength 校验口令强度：长度达标且不是常见弱口令。
func validatePasswordStrength(pwd string) error {
	pwd = strings.TrimSpace(pwd)
	if len(pwd) < minPasswordLength {
		return fail(400, "密码长度至少 "+itoa(minPasswordLength)+" 位")
	}
	switch strings.ToLower(pwd) {
	case "admin123", "123456", "password", "admin", "111111", "000000", "abc123":
		return fail(400, "密码过于简单，请更换")
	}
	return nil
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
	writeJSON(w, http.StatusOK, true)
}
