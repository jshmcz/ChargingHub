package app

import (
	"database/sql"
	"fmt"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// 登录限流、账号锁定与账号枚举防护。
//
// 审计报告 P1-23 指出：登录接口「无限流、无锁定、无审计」，
// 且「users 不存在时不跑 bcrypt → 响应时间差可枚举账号」。
// 本文件把三件事一起解决：
//
//  1. 双维度限流
//     - 账号维度（scope=user，键=归一化登录名）：防「针对某个已知账号的定向爆破」。
//     - IP 维度（scope=ip，键=来源 IP）：防「一个 IP 换着账号批量试口令」的喷洒攻击。
//     两者任一触发即拒绝登录。
//
//  2. 计数键用「登录名」而不是 userID
//     这一点是消除枚举信道的关键。若用 userID 做键，攻击者探测不存在的账号时
//     永远计不到失败次数；于是「账号存在」（会被锁定）与「账号不存在」（永不锁定）
//     的响应就有了可区分的差异 —— 差异本身就是信道。
//     改成用登录名做键后，两种情况走完全相同的代码路径。
//
//  3. 恒定时间口令比对
//     账号不存在时也要跑一次 bcrypt（对比一个固定的假哈希），
//     让「不存在」与「存在但密码错」的响应耗时落在同一量级。
//     否则攻击者用几十个候选手机号测响应时间，就能判断哪些号码已注册。
//
// 此外还做了一件事：**成功登录后清零该账号的失败计数**。
// 否则用户连错 4 次、输对 1 次之后，再错 1 次就被锁 —— 体验很差，
// 而且会逼得用户把密码写在便利贴上，反而降低安全性。

// loginScopeUser 账号维度。
const loginScopeUser = "user"

// loginScopeIP 来源 IP 维度。
const loginScopeIP = "ip"

// dummyPasswordHash 是一个固定的有效 bcrypt 哈希，用于账号不存在时
// 执行一次等价耗时的口令比对，抹平响应时间差。
//
// 它的明文是随机生成后丢弃的不可知字符串，因此任何口令都无法通过比对。
// 注意：不能用空串或非法格式 —— bcrypt 对格式非法的哈希会**立即返回错误**
// 而不执行密钥派生，那样就失去「拉平耗时」的意义了。
var dummyPasswordHash = []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")

// normalizeLoginKey 归一化登录标识，作为账号维度的计数键。
//
// 手机号与邮箱都不区分大小写，因此统一转小写；
// 同时去掉首尾空白，避免 " 13800000000" 与 "13800000000" 被算成两个账号，
// 从而绕过锁定阈值。
func normalizeLoginKey(username string) string {
	return strings.ToLower(strings.TrimSpace(username))
}

// clientIP 提取请求来源 IP。
//
// 默认只用 RemoteAddr（直连部署的真实来源），不采信 X-Forwarded-For ——
// 该头可被客户端任意伪造，采信它等于让攻击者随意切换「来源 IP」绕过 IP 维度限流。
// 只有显式开启 TRUST_PROXY（确认部署在 Nginx 等反代之后）才采信反代头。
func (a *App) clientIP(r *http.Request) string {
	if a.Cfg.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			// XFF 形如 "client, proxy1, proxy2"，第一个才是最初的客户端。
			first := strings.TrimSpace(strings.Split(xff, ",")[0])
			if first != "" {
				return first
			}
		}
		if rip := strings.TrimSpace(r.Header.Get("X-Real-IP")); rip != "" {
			return rip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return strings.TrimSpace(r.RemoteAddr)
	}
	return host
}

// loginLimitPolicy 返回某个维度的失败阈值与锁定时长。
// 阈值为 0 表示该维度不启用。
func (a *App) loginLimitPolicy(scope string) (maxFails int, lockMinutes int) {
	switch scope {
	case loginScopeUser:
		return a.Cfg.LoginMaxAccountFails, a.Cfg.LoginLockMinutes
	case loginScopeIP:
		return a.Cfg.LoginMaxIPFails, a.Cfg.LoginLockMinutes
	}
	return 0, 0
}

// loginLockedUntil 查询某个维度当前是否处于锁定期，返回锁定截止时间。
// 未锁定时返回零值。
func (a *App) loginLockedUntil(scope, key string) (time.Time, error) {
	var lockedUntil string
	err := a.DB.QueryRow(`SELECT locked_until FROM login_attempts WHERE scope=? AND scope_key=?`,
		scope, key).Scan(&lockedUntil)
	if err == sql.ErrNoRows {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	if lockedUntil == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, lockedUntil)
	if err != nil {
		return time.Time{}, nil
	}
	return t, nil
}

// checkLoginAllowed 检查登录是否被限流/锁定拦截。
//
// 返回值 blocked 为 true 时表示应当拒绝；remain 是剩余锁定秒数（用于提示用户）。
//
// 判定顺序：先看账号维度再看 IP 维度。账号维度先判，是因为它更精确 ——
// 同一个账号被锁不该只是因为它的 IP 恰好在别处也失败过。
func (a *App) checkLoginAllowed(loginKey, ip string) (blocked bool, remain int) {
	now := time.Now()
	scopes := []struct {
		scope string
		key   string
	}{
		{loginScopeUser, loginKey},
		{loginScopeIP, ip},
	}
	for _, s := range scopes {
		if s.key == "" {
			continue
		}
		maxFails, _ := a.loginLimitPolicy(s.scope)
		if maxFails <= 0 {
			continue
		}
		until, err := a.loginLockedUntil(s.scope, s.key)
		if err != nil {
			// 查不到锁定状态时**放行**而不是拒绝：限流是防护措施，
			// 数据库异常不应把正常用户挡在门外（否则 DB 一抖全员登不上）。
			continue
		}
		if until.IsZero() {
			continue
		}
		if now.Before(until) {
			return true, int(until.Sub(now).Seconds()) + 1
		}
		// 锁定期已过，清掉这条记录，下一次失败重新计数。
		_, _ = a.DB.Exec(`DELETE FROM login_attempts WHERE scope=? AND scope_key=?`, s.scope, s.key)
	}
	return false, 0
}

// recordLoginFailure 记录一次登录失败，并在达到阈值时锁定。
//
// 失败计数带「统计窗口」：距上次失败超过窗口时间的，计数归零重新算。
// 否则用户一年前输错一次、今天又输错一次，也会被当成连续失败而锁定。
//
// 账号维度与 IP 维度分别记账：定向爆破只撞账号维度，
// 喷洒攻击（一个 IP 换账号）只撞 IP 维度。
func (a *App) recordLoginFailure(loginKey, ip string) {
	now := time.Now()
	window := time.Duration(a.Cfg.LoginFailWindowMinutes) * time.Minute
	if window <= 0 {
		window = 15 * time.Minute
	}
	scopes := []struct {
		scope string
		key   string
	}{
		{loginScopeUser, loginKey},
		{loginScopeIP, ip},
	}
	for _, s := range scopes {
		if s.key == "" {
			continue
		}
		maxFails, lockMinutes := a.loginLimitPolicy(s.scope)
		if maxFails <= 0 {
			continue
		}
		if lockMinutes <= 0 {
			lockMinutes = 15
		}

		var failCount int
		var lastFail string
		err := a.DB.QueryRow(`SELECT fail_count,last_fail_at FROM login_attempts WHERE scope=? AND scope_key=?`,
			s.scope, s.key).Scan(&failCount, &lastFail)
		if err != nil && err != sql.ErrNoRows {
			continue
		}
		// 统计窗口外的历史失败不计入本次计数。
		if lastFail != "" {
			if t, perr := time.Parse(time.RFC3339, lastFail); perr == nil && now.Sub(t) > window {
				failCount = 0
			}
		}
		failCount++

		lockedUntil := ""
		if failCount >= maxFails {
			until := now.Add(time.Duration(lockMinutes) * time.Minute)
			lockedUntil = clock.Format2(until)
		}
		if err == sql.ErrNoRows {
			_, _ = a.DB.Exec(`INSERT INTO login_attempts(scope,scope_key,fail_count,first_fail_at,last_fail_at,locked_until,updated_at)
				VALUES(?,?,?,?,?,?,?)`, s.scope, s.key, failCount, now.Format(time.RFC3339), now.Format(time.RFC3339), lockedUntil, now.Format(time.RFC3339))
		} else {
			_, _ = a.DB.Exec(`UPDATE login_attempts SET fail_count=?,last_fail_at=?,locked_until=?,updated_at=?
				WHERE scope=? AND scope_key=?`, failCount, now.Format(time.RFC3339), lockedUntil, now.Format(time.RFC3339), s.scope, s.key)
		}
		a.logf("login failed scope=%s key=%s fails=%d locked=%v", s.scope, s.key, failCount, lockedUntil != "")
	}
}

// clearLoginFailures 登录成功后清零账号维度的失败计数。
//
// 只清账号维度：IP 维度的计数代表「这个 IP 在乱试口令」，
// 一次成功登录不应把整个 IP 的失败历史抹掉（否则攻击者用一个正常账号
// 反复成功登录就能洗掉自己的喷洒痕迹）。
func (a *App) clearLoginFailures(loginKey string) {
	if loginKey == "" {
		return
	}
	_, _ = a.DB.Exec(`DELETE FROM login_attempts WHERE scope=? AND scope_key=?`, loginScopeUser, loginKey)
}

// verifyLoginPassword 校验口令，返回是否通过。
//
// 关键点：**账号不存在时也要执行一次 bcrypt 比对**（对比固定假哈希），
// 使「账号不存在」与「密码错误」的响应耗时落在同一量级，
// 消除通过响应时间枚举已注册手机号/邮箱的侧信道。
//
// 另外，账号被停用（status != active）时同样走完整的 bcrypt 比对 ——
// 停用账号的存在性也不该通过耗时暴露。
func verifyLoginPassword(hash, password string) bool {
	if hash == "" {
		// 账号不存在：用假哈希做一次等价耗时的比对，结果必然是不匹配。
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(password))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// loginLockedMessage 生成锁定提示文案。
func loginLockedMessage(remain int) string {
	if remain <= 0 {
		return "登录尝试过于频繁，请稍后再试"
	}
	if remain%60 != 0 && remain < 60 {
		return fmt.Sprintf("登录尝试过于频繁，请在 %d 秒后重试", remain)
	}
	mins := (remain + 59) / 60
	return fmt.Sprintf("登录尝试过于频繁，请在 %d 分钟后重试", mins)
}
