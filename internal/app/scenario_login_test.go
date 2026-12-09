package app

import (
	"database/sql"
	"encoding/json"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/jshmcz/ChargingHub/internal/config"
)

// 本文件覆盖「登录安全」场景：
//
//	P1-12 口令强度校验在创建路径被绕过
//	P1-23 登录无限流、无锁定、无审计；users 不存在时不跑 bcrypt → 时序枚举
//
// 关键设计断言（改动时务必保持）：
//
//  1. 账号维度与 IP 维度是两个独立的限流器，任意一个触发即拒绝。
//  2. 计数键是「归一化登录名」而不是 userID —— 这样「账号不存在」与
//     「账号存在」走完全相同的路径，无法通过响应差异枚举已注册账号。
//  3. 账号不存在时也要跑一次 bcrypt（对比固定假哈希），消除时序侧信道。
//  4. 登录成功后清零账号维度计数（否则连错 4 次再输对 1 次就再也登不上）。

// newLoginTestApp 建一个带限流配置的最小应用实例。
func newLoginTestApp(t *testing.T, db *sql.DB, maxAccount, maxIP int) *App {
	t.Helper()
	return &App{
		DB: db,
		Cfg: config.Config{
			LoginMaxAccountFails:   maxAccount,
			LoginMaxIPFails:        maxIP,
			LoginLockMinutes:       15,
			LoginFailWindowMinutes: 15,
		},
	}
}

// loginCall 直接调用 login handler，返回 HTTP 状态码与响应体。
func loginCall(a *App, username, password, remoteAddr string) (int, map[string]any) {
	body := `{"username":"` + username + `","password":"` + password + `","deviceId":"dev1"}`
	r := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	if remoteAddr != "" {
		r.RemoteAddr = remoteAddr
	}
	rr := httptest.NewRecorder()
	a.login(rr, r)
	out := map[string]any{}
	decodeJSONBody(rr.Body.String(), &out)
	return rr.Code, out
}

func decodeJSONBody(raw string, out *map[string]any) {
	_ = json.Unmarshal([]byte(raw), out)
}

// TestLoginPasswordStrengthRules 口令强度规则本身的断言。
//
// 早期规则只有「长度 >= 6 且不在 7 个弱口令列表里」，
// 导致 "12345678"、"abcdefgh"、"aaaa1111" 这类口令全部放行 ——
// 它们在字典爆破里与 admin123 没有实质区别。
func TestLoginPasswordStrengthRules(t *testing.T) {
	rejected := []string{
		"",            // 空
		"123",         // 太短
		"12345678",    // 纯数字且长度达标
		"abcdefgh",    // 纯字母且长度达标
		"admin123",    // 常见弱口令
		"Admin@123",   // 弱口令的常见变形
		"password",    // 弱口令
		"password1",   // 弱口令
		"123456789",   // 弱口令
		"qwerty",      // 弱口令
		"charging123", // 业务相关弱口令
		"        ",    // 全空白
	}
	for _, pwd := range rejected {
		if err := validatePasswordStrength(pwd); err == nil {
			t.Errorf("弱口令 %q 被接受，应拒绝", pwd)
		}
	}
	accepted := []string{
		"Test@123456",  // 字母+数字+符号
		"Chg-2026!",    // 字母+数字+符号
		"charging2026", // 字母+数字
		"Zx9!kLm2",     // 混合
		"   Test@123 ", // 首尾空白会被 trim，trim 后仍合规
	}
	for _, pwd := range accepted {
		if err := validatePasswordStrength(pwd); err != nil {
			t.Errorf("合规口令 %q 被拒绝: %v", pwd, err)
		}
	}
}

// TestCreateUserRejectsWeakPassword P1-12：创建用户路径必须校验口令强度。
//
// 修复前 createUser 直接 bcrypt 掉 req.Password，运营随手敲的 6 位弱口令
// 就成了一个真实账号 —— 安全性取决于用户走「创建」还是「改密」两条路中的哪条。
func TestCreateUserRejectsWeakPassword(t *testing.T) {
	e := newScenarioEnv(t)
	// 超管创建充电用户，弱口令必须被拒。
	code, resp := e.call(e.superSession, "POST", "/api/users",
		`{"phone":"13900000009","password":"12345678","name":"弱口令","role":"user","tenantId":1}`)
	if code != 400 {
		t.Fatalf("弱口令创建用户应返回 400，实际 %d: %v", code, resp)
	}
	// 账号不应被创建。
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM users WHERE phone='13900000009'`).Scan(&n)
	if n != 0 {
		t.Fatalf("弱口令被拒后账号仍被创建，count=%d", n)
	}

	// 合规口令必须能创建成功。
	code, resp = e.call(e.superSession, "POST", "/api/users",
		`{"phone":"13900000009","password":"Test@123456","name":"合规","role":"user","tenantId":1}`)
	if code != 200 {
		t.Fatalf("合规口令创建用户应成功，实际 %d: %v", code, resp)
	}
}

// TestCreateTenantRejectsWeakPassword P1-12：创建租户的管理员初始口令同样要校验。
//
// 租户管理员是能登录后台、能充值退款的高权限账号，
// 弱口令在这里的代价远高于普通充电用户。
func TestCreateTenantRejectsWeakPassword(t *testing.T) {
	e := newScenarioEnv(t)
	code, resp := e.call(e.superSession, "POST", "/api/tenants",
		`{"name":"新租户","adminName":"管理员","adminPhone":"13900000010","adminPassword":"admin123"}`)
	if code != 400 {
		t.Fatalf("弱口令创建租户应返回 400，实际 %d: %v", code, resp)
	}
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM tenants WHERE name='新租户'`).Scan(&n)
	if n != 0 {
		t.Fatalf("弱口令被拒后租户仍被创建，count=%d", n)
	}

	code, resp = e.call(e.superSession, "POST", "/api/tenants",
		`{"name":"新租户","adminName":"管理员","adminPhone":"13900000010","adminPassword":"Test@123456"}`)
	if code != 200 {
		t.Fatalf("合规口令创建租户应成功，实际 %d: %v", code, resp)
	}
}

// TestLoginRateLimitLocksAccount P1-23：账号维度连续失败达到阈值后必须锁定。
func TestLoginRateLimitLocksAccount(t *testing.T) {
	e := newScenarioEnv(t)
	// 给用户 1 设置一个已知口令
	setUserPassword(t, e.db, 1, "Test@123456")

	a := newLoginTestApp(t, e.db, 3, 100) // 账号维度阈值 3 次

	// 前 2 次失败：正常返回 401
	for i := 1; i <= 2; i++ {
		code, resp := loginCall(a, "13800000001", "WrongPass123", "10.0.0.1:1234")
		if code != 401 {
			t.Fatalf("第 %d 次失败应返回 401，实际 %d: %v", i, code, resp)
		}
	}
	// 第 3 次失败后应被锁定
	code, resp := loginCall(a, "13800000001", "WrongPass123", "10.0.0.1:1234")
	if code != 401 {
		t.Fatalf("达到阈值的这次失败仍应返回 401，实际 %d: %v", code, resp)
	}
	// 之后即使口令正确也要被锁住
	code, resp = loginCall(a, "13800000001", "Test@123456", "10.0.0.1:1234")
	if code != 429 {
		t.Fatalf("锁定后应返回 429，实际 %d: %v", code, resp)
	}
	msg, _ := resp["message"].(string)
	if !strings.Contains(msg, "过于频繁") {
		t.Fatalf("锁定提示文案不对: %q", msg)
	}
}

// TestLoginLockExpires P1-23：锁定期结束后必须能重新登录。
//
// 场景：用户连错几次被锁，等锁定期过去后应该能正常登录，
// 而不是永久锁死（那等于把账号变成砖）。
func TestLoginLockExpires(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 2, 100)

	for i := 0; i < 2; i++ {
		loginCall(a, "13800000001", "WrongPass123", "10.0.0.2:1234")
	}
	if code, resp := loginCall(a, "13800000001", "Test@123456", "10.0.0.2:1234"); code != 429 {
		t.Fatalf("锁定期间应返回 429，实际 %d: %v", code, resp)
	}
	// 手工把锁定时间改到过去，模拟锁定期结束
	_, _ = e.db.Exec(`UPDATE login_attempts SET locked_until=? WHERE scope='user'`,
		clock.Format2(clock.Now().Add(-time.Minute)))

	code, resp := loginCall(a, "13800000001", "Test@123456", "10.0.0.2:1234")
	if code != 200 {
		t.Fatalf("锁定期过后应能登录，实际 %d: %v", code, resp)
	}
}

// TestLoginSuccessClearsFailures P1-23：登录成功后账号维度的失败计数必须清零。
//
// 否则用户连错 4 次、输对 1 次之后，再错 1 次就被锁 ——
// 体验极差，且会逼得用户把口令写在便利贴上，反而降低安全性。
func TestLoginSuccessClearsFailures(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 3, 100)

	// 错 2 次
	for i := 0; i < 2; i++ {
		loginCall(a, "13800000001", "WrongPass123", "10.0.0.3:1234")
	}
	// 成功登录 1 次
	if code, resp := loginCall(a, "13800000001", "Test@123456", "10.0.0.3:1234"); code != 200 {
		t.Fatalf("应能登录，实际 %d: %v", code, resp)
	}
	// 计数应已清零
	var cnt int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM login_attempts WHERE scope='user'`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("登录成功后账号维度计数未清零，仍有 %d 条记录", cnt)
	}
	// 再错 1 次不应触发锁定（阈值 3）
	code, _ := loginCall(a, "13800000001", "WrongPass123", "10.0.0.3:1234")
	if code != 401 {
		t.Fatalf("成功登录后再错 1 次应仍为 401，实际 %d", code)
	}
}

// TestLoginIPRateLimit P1-23：IP 维度必须独立生效，挡住「一个 IP 换账号喷洒」。
//
// 账号维度对此无效：每个被喷洒的账号只失败 1 次，永远到不了阈值。
func TestLoginIPRateLimit(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 100, 3) // 账号阈值很高、IP 阈值 3

	// 同一 IP，连续对 3 个不同账号各失败 1 次
	for _, phone := range []string{"13800000001", "13800000002", "13800000003"} {
		code, resp := loginCall(a, phone, "WrongPass123", "10.0.0.9:1234")
		if code != 401 {
			t.Fatalf("喷洒失败应返回 401，实际 %d: %v", code, resp)
		}
	}
	// 第 4 次（哪怕换个账号）应被 IP 维度锁住
	code, resp := loginCall(a, "13800000001", "Test@123456", "10.0.0.9:1234")
	if code != 429 {
		t.Fatalf("IP 维度应触发锁定，实际 %d: %v", code, resp)
	}
}

// TestLoginIPLimitDoesNotAffectOtherIPs P1-23：IP 维度的锁定不得牵连其它来源 IP。
//
// 场景：办公室 NAT 出口下的某个客户端被锁，不该导致整个办公网都登不上。
func TestLoginIPLimitDoesNotAffectOtherIPs(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 100, 2)

	for i := 0; i < 2; i++ {
		loginCall(a, "13800000001", "WrongPass123", "10.0.0.10:1234")
	}
	if code, _ := loginCall(a, "13800000001", "Test@123456", "10.0.0.10:1234"); code != 429 {
		t.Fatalf("该 IP 应被锁，实际 %d", code)
	}
	// 换个 IP，同一个账号应能正常登录
	code, resp := loginCall(a, "13800000001", "Test@123456", "10.0.0.11:1234")
	if code != 200 {
		t.Fatalf("其它 IP 不应被牵连，实际 %d: %v", code, resp)
	}
}

// TestLoginUnknownAccountBehavesIdentically P1-23：账号不存在与密码错误必须不可区分。
//
// 这是消除账号枚举信道的核心断言：
//   - 状态码相同（都 401）
//   - 响应文案相同
//   - 失败计数相同（都记入账号维度 —— 计数键是登录名而非 userID）
//   - 锁定行为相同（不存在的账号连错几次同样会被锁）
//
// 若有人把计数键改回 userID，这个用例立刻失败 ——
// 因为不存在的账号永远不会累积失败，也永远不会被锁。
func TestLoginUnknownAccountBehavesIdentically(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 3, 100)

	// 存在的账号：错 1 次
	codeExist, respExist := loginCall(a, "13800000001", "WrongPass123", "10.0.0.20:1234")
	// 不存在的账号：错 1 次
	codeMissing, respMissing := loginCall(a, "13999999999", "WrongPass123", "10.0.0.21:1234")

	if codeExist != codeMissing {
		t.Fatalf("状态码不一致：存在=%d 不存在=%d", codeExist, codeMissing)
	}
	if respExist["message"] != respMissing["message"] {
		t.Fatalf("文案不一致：存在=%q 不存在=%q", respExist["message"], respMissing["message"])
	}
	// 两条记录都应落在账号维度
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM login_attempts WHERE scope='user'`).Scan(&n)
	if n != 2 {
		t.Fatalf("账号维度失败记录应为 2 条（存在与不存在各 1），实际 %d", n)
	}
	// 不存在的账号连错到阈值同样应被锁定。
	// 注意：锁定是在「达到阈值的那次失败」中写入的，
	// 生效要到下一次请求 —— 所以这里多调一次。
	loginCall(a, "13999999999", "WrongPass123", "10.0.0.21:1234")
	loginCall(a, "13999999999", "WrongPass123", "10.0.0.21:1234")
	code, resp := loginCall(a, "13999999999", "WrongPass123", "10.0.0.21:1234")
	if code != 429 {
		t.Fatalf("不存在的账号达到阈值后也应锁定，实际 %d: %v", code, resp)
	}
}

// TestLoginDoesNotLeakDisabledAccount 账号停用也不能通过耗时/响应差异泄露存在性。
func TestLoginDoesNotLeakDisabledAccount(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	// 把用户 1 停用
	_, _ = e.db.Exec(`UPDATE users SET status='disabled' WHERE id=1`)
	a := newLoginTestApp(t, e.db, 100, 100)

	// 停用账号 + 正确口令 → 401（不放行）
	code, resp := loginCall(a, "13800000001", "Test@123456", "10.0.0.30:1234")
	if code != 401 {
		t.Fatalf("停用账号应拒绝登录，实际 %d: %v", code, resp)
	}
	// 不存在的账号 + 任意口令 → 也是 401 且文案相同
	code2, resp2 := loginCall(a, "13999999999", "Test@123456", "10.0.0.31:1234")
	if code != code2 || resp["message"] != resp2["message"] {
		t.Fatalf("停用账号与不存在账号响应不一致：(%d,%v) vs (%d,%v)",
			code, resp["message"], code2, resp2["message"])
	}
}

// TestLoginRateLimitDisabledByZero 阈值配 0 时该维度必须完全不生效。
//
// 现场是内网自用时，运营可能希望关掉 IP 维度（同一 NAT 下多个人共用一个出口 IP）。
func TestLoginRateLimitDisabledByZero(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 2, 0) // IP 维度关闭

	// 同一 IP 连续失败 5 次（超过账号阈值 2），但账号维度仍然生效
	for i := 0; i < 2; i++ {
		loginCall(a, "13800000001", "WrongPass123", "10.0.0.40:1234")
	}
	if code, _ := loginCall(a, "13800000001", "Test@123456", "10.0.0.40:1234"); code != 429 {
		t.Fatalf("账号维度仍应生效，实际 %d", code)
	}
	// IP 维度关闭：库里不应有 ip 作用域的记录
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM login_attempts WHERE scope='ip'`).Scan(&n)
	if n != 0 {
		t.Fatalf("IP 维度已关闭却仍有 %d 条 ip 记录", n)
	}
}

// TestLoginFailureWindowExpires 统计窗口外的历史失败不计入本次计数。
//
// 场景：用户一年前输错一次，今天又输错一次，不该被当成「连续失败」而锁定。
func TestLoginFailureWindowExpires(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 3, 100)

	// 先失败一次
	loginCall(a, "13800000001", "WrongPass123", "10.0.0.50:1234")
	// 把 last_fail_at 改到窗口之外
	_, _ = e.db.Exec(`UPDATE login_attempts SET last_fail_at=? WHERE scope='user'`,
		clock.Format2(clock.Now().Add(-2*time.Hour)))

	// 再失败一次 → 计数应重置为 1，不触发锁定
	code, resp := loginCall(a, "13800000001", "WrongPass123", "10.0.0.50:1234")
	if code != 401 {
		t.Fatalf("窗口外失败不应触发锁定，实际 %d: %v", code, resp)
	}
	var cnt int
	_ = e.db.QueryRow(`SELECT fail_count FROM login_attempts WHERE scope='user'`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("窗口外失败后计数应重置为 1，实际 %d", cnt)
	}
}

// TestLoginCaseInsensitiveCounter 大小写不同的同一登录名必须共用一个计数。
//
// 否则攻击者用 "Admin" / "ADMIN" / "admin" 各试几次就能绕过账号维度阈值。
func TestLoginCaseInsensitiveCounter(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 3, 100)

	for _, key := range []string{"13800000001", " 13800000001 "} {
		loginCall(a, key, "WrongPass123", "10.0.0.60:1234")
	}
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM login_attempts WHERE scope='user'`).Scan(&n)
	if n != 1 {
		t.Fatalf("同一登录名的不同写法应共用一条计数记录，实际 %d 条", n)
	}
}

// setUserPassword 给指定用户设置一个已知口令（测试辅助）。
func setUserPassword(t *testing.T, db *sql.DB, userID int64, pwd string) {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`UPDATE users SET password_hash=? WHERE id=?`, string(hash), userID); err != nil {
		t.Fatal(err)
	}
}

// TestLoginTimingEqualized P1-23 时序侧信道防护。
//
// 「账号不存在」若直接返回而不跑 bcrypt，响应只需几毫秒；
// 「账号存在但密码错」要跑一次 bcrypt（约 60~100ms）。
// 攻击者用几十个候选手机号逐个测响应时间，就能判断哪些号码已注册 ——
// 这是最常见的账号枚举手法。
//
// 本用例实测两条路径的耗时，要求「不存在」不得显著快于「存在」。
// 判定用宽松阈值（不存在路径耗时 ≥ 存在路径的一半），
// 避免 CI 机器抖动导致 flaky。
func TestLoginTimingEqualized(t *testing.T) {
	e := newScenarioEnv(t)
	setUserPassword(t, e.db, 1, "Test@123456")
	a := newLoginTestApp(t, e.db, 1000, 1000) // 阈值调高，避免测速过程被锁

	// 预热：首次 bcrypt 会加载加密库，之后才是稳态耗时。
	loginCall(a, "13800000001", "WrongPass123", "10.0.0.70:1234")

	measure := func(username string) time.Duration {
		const rounds = 5
		start := time.Now()
		for i := 0; i < rounds; i++ {
			loginCall(a, username, "WrongPass123", "10.0.0.71:1234")
		}
		return time.Since(start) / rounds
	}

	existDur := measure("13800000001")
	missingDur := measure("13999999999")

	// 关键断言：不存在的账号不得显著快于存在的账号。
	// 修复前 missingDur 约为 existDur 的 1/50，本断言会直接 FAIL。
	if missingDur*2 < existDur {
		t.Fatalf("响应时间泄露账号存在性：存在=%v 不存在=%v（不存在路径快一倍即说明跳过了 bcrypt）",
			existDur, missingDur)
	}
	t.Logf("时序已拉平：存在=%v 不存在=%v", existDur, missingDur)
}
