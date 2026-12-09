package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 本文件是「充值 / 退款 / 充电全流程」的场景模拟测试。
//
// 与 funds_test / preauth_test 的区别：那些是针对单个修复点的回归用例，
// 这里做的是**场景枚举**——把租户日常运营里真实会遇到的操作序列
// （充值、幂等重试、越权、退款、启动、充电、停止、结算、退款再充值……）
// 逐个跑一遍，并对每一步校验「账实一致」不变量。
//
// 核心不变量（任何场景结束后都必须成立）：
//   I1  wallet.balance_cents == Σ(该钱包所有流水 amount_cents)
//   I2  wallet.frozen_cents  == Σ(未冲销订单的 pre_auth_cents)
//   I3  wallet.frozen_cents >= 0，balance 可为负但不得低于透支上限
//   I4  不存在「订单已结算但仍有冻结」或「订单已终态却仍 charging」的悬挂状态
//   I5  一把枪至多有一笔 charging 订单

// scenarioEnv 是场景测试的运行时环境。
type scenarioEnv struct {
	t   *testing.T
	db  *sql.DB
	app *App
	// 桩/枪
	pileID   int64
	gunID    int64
	gunID2   int64
	tenantID int64
	// 租户管理员会话
	adminSession Session
	// 充电用户
	userID    int64
	tuID      int64
	userPhone string
	// 超管
	superSession Session
	// sessionSeq 保证每次建会话的 token 唯一。
	tokenSeq int64
}

// newScenarioEnv 建一个贴近生产的场景库：
// 租户1 / 场站1(在线桩+2枪) / 租户管理员 / 充电用户(已充值) / 超管。
func newScenarioEnv(t *testing.T) *scenarioEnv {
	t.Helper()
	db := newFundsTestDB(t)

	// sessions 表：场景测试走真实鉴权路径（Authorization 头 + sessions 行）。
	if _, err := db.Exec(`CREATE TABLE sessions(token TEXT PRIMARY KEY, user_id INTEGER NOT NULL,
		tenant_id INTEGER NOT NULL DEFAULT 0, tenant_user_id INTEGER NOT NULL DEFAULT 0,
		role TEXT NOT NULL, device_id TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '',
		ua TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, last_active TEXT NOT NULL,
		expires_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	// order_anomalies：设备网关写入的账实差异表
	if _, err := db.Exec(`CREATE TABLE order_anomalies(id INTEGER PRIMARY KEY AUTOINCREMENT,
		order_id INTEGER NOT NULL, device_no TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
		reported_wh INTEGER NOT NULL DEFAULT 0, booked_wh INTEGER NOT NULL DEFAULT 0,
		created_at TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	// 注：login_attempts（登录限流计数与锁定状态）由 newFundsTestDB 统一创建。

	// 桩：在线、启用；两把枪
	// last_seen_at 必须是「当前时间」——markOfflinePiles 按心跳超时把桩标记为 offline，
	// 用固定的旧时间戳会让所有依赖「桩在线」的场景失效。
	nowTs := clock.NowString()
	if _, err := db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,notify_enabled,last_seen_at,created_at)
		VALUES(1,1,1,'32068400000001','online',1,1,?,?)`, nowTs, nowTs); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at)
		VALUES(1,1,1,1,'G1','T1','idle','2026-12-08T00:00:00Z'),
		       (2,1,1,2,'G2','T2','idle','2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	// 场站：启动门槛 10 元、预扣 20 元、电价 100 分/度、服务费 20 分/度
	if _, err := db.Exec(`UPDATE stations SET start_threshold_cents=1000, pre_auth_cents=2000,
		price_cents_per_kwh=100, service_fee_cents_per_kwh=20, loss_percent=0, tariff_mode='flat',
		stop_threshold_cents=500, warn_threshold_cents=800 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	// 租户管理员（另一个 user 行，tenant_users 关联 role=tenant_admin）
	if _, err := db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(90,'13900000090','','x','租户管理员','tenant_admin','active','2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status,created_at)
		VALUES(90,1,90,'tenant_admin','active','2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	// 超管
	if _, err := db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(99,'13900000099','','x','平台超管','super','active','2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	env := &scenarioEnv{
		t: t, db: db, app: &App{DB: db},
		pileID: 1, gunID: 1, gunID2: 2, tenantID: 1,
		userID: 1, tuID: 1, userPhone: "13800000001",
		adminSession: Session{Role: "tenant_admin", TenantID: 1, TenantUserID: 90, UserID: 90},
		superSession: Session{Role: "super", TenantID: 0, TenantUserID: 0, UserID: 99},
	}
	env.app.Cfg.ChargeStaleMinutes = 30
	return env
}

// walletState 读取钱包快照。
type walletState struct {
	Balance   int64
	Frozen    int64
	Available int64
}

func (e *scenarioEnv) wallet() walletState {
	e.t.Helper()
	var w walletState
	err := e.db.QueryRow(`SELECT balance_cents,frozen_cents FROM wallets WHERE tenant_id=1 AND tenant_user_id=1`).
		Scan(&w.Balance, &w.Frozen)
	if err != nil {
		e.t.Fatalf("read wallet: %v", err)
	}
	w.Available = w.Balance - w.Frozen
	return w
}

// ledgerSum 求该钱包所有流水金额之和。
func (e *scenarioEnv) ledgerSum() int64 {
	e.t.Helper()
	var s sql.NullInt64
	err := e.db.QueryRow(`SELECT SUM(amount_cents) FROM wallet_ledgers WHERE tenant_id=1 AND tenant_user_id=1`).Scan(&s)
	if err != nil {
		e.t.Fatalf("sum ledgers: %v", err)
	}
	return s.Int64
}

// assertLedgerConsistent 校验不变量 I1：账面余额 == 流水累加。
func (e *scenarioEnv) assertLedgerConsistent(step string) {
	e.t.Helper()
	w := e.wallet()
	sum := e.ledgerSum()
	if w.Balance != sum {
		e.t.Fatalf("[%s] 账实不符 I1：账面余额 %d 分，流水累加 %d 分，差 %d 分",
			step, w.Balance, sum, w.Balance-sum)
	}
}

// assertFreezeConsistent 校验不变量 I2：冻结额 == 未冲销订单的预扣之和。
func (e *scenarioEnv) assertFreezeConsistent(step string) {
	e.t.Helper()
	w := e.wallet()
	var expect int64
	err := e.db.QueryRow(`SELECT COALESCE(SUM(pre_auth_cents),0) FROM orders
		WHERE tenant_user_id=1 AND pre_auth_released=0 AND status IN ('charging','pending_settle')`).Scan(&expect)
	if err != nil {
		e.t.Fatalf("sum pre_auth: %v", err)
	}
	if w.Frozen != expect {
		e.t.Fatalf("[%s] 冻结额不符 I2：钱包冻结 %d 分，未冲销订单预扣合计 %d 分",
			step, w.Frozen, expect)
	}
}

// assertAllInvariants 一次性校验全部不变量。
func (e *scenarioEnv) assertAllInvariants(step string) {
	e.t.Helper()
	e.assertLedgerConsistent(step)
	e.assertFreezeConsistent(step)
	w := e.wallet()
	if w.Frozen < 0 {
		e.t.Fatalf("[%s] 冻结额为负 I3：%d 分", step, w.Frozen)
	}
	// I5：同一枪不得有两笔 charging 订单
	var dup int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM (
		SELECT gun_id FROM orders WHERE status='charging' GROUP BY gun_id HAVING COUNT(*)>1
	)`).Scan(&dup); err != nil {
		e.t.Fatalf("check dup charging: %v", err)
	}
	if dup > 0 {
		e.t.Fatalf("[%s] 同一枪存在多笔 charging 订单 I5", step)
	}
	// I4：订单终态与冻结必须匹配 —— 不允许「已 settled 却仍冻结」
	var leaked int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM orders o
		WHERE o.tenant_user_id=1 AND o.pre_auth_released=0 AND o.pre_auth_cents>0
		  AND o.status NOT IN ('charging','pending_settle')`).Scan(&leaked); err != nil {
		e.t.Fatalf("check leaked preauth: %v", err)
	}
	if leaked > 0 {
		e.t.Fatalf("[%s] 有 %d 笔终态订单仍挂着未冲销的预扣 I4", step, leaked)
	}
}

// call 发起一次带会话的 HTTP 请求，返回状态码与解析后的响应体。
//
// 会话通过真实的 Authorization 头 + sessions 表记录建立，
// 而不是往 context 里塞 Session —— 这样 requireAuth 中间件、
// requireRoles 角色校验、租户作用域都会真实生效，
// 测试走的是与生产完全一致的路径。
func (e *scenarioEnv) call(s Session, method, path, body string) (int, map[string]any) {
	e.t.Helper()
	token := e.sessionToken(s)
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, path, nil)
	} else {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	r.Header.Set("Authorization", "Bearer "+token)
	rr := httptest.NewRecorder()
	e.app.Routes().ServeHTTP(rr, r)
	out := map[string]any{}
	if ct := rr.Header().Get("Content-Type"); strings.Contains(ct, "application/json") {
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
	}
	return rr.Code, out
}

// sessionToken 为给定身份建立一个有效的登录会话，返回 token。
func (e *scenarioEnv) sessionToken(s Session) string {
	e.t.Helper()
	e.tokenSeq++
	token := fmt.Sprintf("tok-%s-%d-%d", s.Role, s.UserID, e.tokenSeq)
	_, err := e.db.Exec(`INSERT INTO sessions(token,user_id,tenant_id,tenant_user_id,role,device_id,ip,ua,created_at,last_active,expires_at)
		VALUES(?,?,?,?,?,?,'127.0.0.1','scenario-test',?,?,?)`,
		token, s.UserID, s.TenantID, s.TenantUserID, s.Role, "scenario",
		clock.NowString(), clock.NowString(),
		clock.Format2(clock.Now().Add(24*time.Hour)))
	if err != nil {
		e.t.Fatalf("create session: %v", err)
	}
	return token
}

// dataOf 从统一响应包装 {"code","message","data"} 中取出 data 部分。
func dataOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	d, ok := resp["data"].(map[string]any)
	if !ok {
		t.Fatalf("响应缺少 data 对象：%v", resp)
	}
	return d
}

// seedBalance 直接设定余额，并写入一条等额充值流水以保持账实一致。
// 用于构造「余额已被花掉」的初始状态。
func (e *scenarioEnv) seedBalance(cents int64) {
	e.t.Helper()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=?,frozen_cents=0 WHERE id=1`, cents)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	if cents > 0 {
		_, _ = e.db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
			method,voucher_no,remark,operator_id,biz_no,created_at)
			VALUES(1,1,1,'recharge',?,?,'cash','','场景基线',0,'seed:baseline','2026-12-08T00:00:00Z')`, cents, cents)
	}
}

// recharge 走 HTTP 接口充值，返回状态码与 data。
func (e *scenarioEnv) recharge(amount int64, bizNo, remark string) (int, map[string]any) {
	e.t.Helper()
	body := fmt.Sprintf(`{"userId":%d,"amountCents":%d,"method":"cash","remark":%q,"bizNo":%q}`,
		e.userID, amount, remark, bizNo)
	return e.call(e.adminSession, http.MethodPost, "/api/wallet/recharge", body)
}

// refund 走 HTTP 接口退款。
func (e *scenarioEnv) refund(amount int64, bizNo string) (int, map[string]any) {
	e.t.Helper()
	body := fmt.Sprintf(`{"userId":%d,"amountCents":%d,"method":"cash","remark":"退款","bizNo":%q}`,
		e.userID, amount, bizNo)
	return e.call(e.adminSession, http.MethodPost, "/api/wallet/refund", body)
}

// startCharge 走 HTTP 接口启动充电，返回状态码与 data。
func (e *scenarioEnv) startCharge(gunID int64) (int, map[string]any) {
	e.t.Helper()
	body := fmt.Sprintf(`{"gunId":%d,"userId":%d}`, gunID, e.userID)
	return e.call(e.adminSession, http.MethodPost, "/api/charge/start", body)
}

// stopCharge 走 HTTP 接口停止充电。
func (e *scenarioEnv) stopCharge(gunID int64) (int, map[string]any) {
	e.t.Helper()
	body := fmt.Sprintf(`{"gunId":%d}`, gunID)
	return e.call(e.adminSession, http.MethodPost, "/api/charge/stop", body)
}

// lastOrderID 取该用户最后一笔订单 ID。
func (e *scenarioEnv) lastOrderID() int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM orders WHERE tenant_user_id=1`).Scan(&id); err != nil {
		e.t.Fatalf("last order: %v", err)
	}
	return id
}

// orderStatus 读订单状态。
func (e *scenarioEnv) orderStatus(id int64) string {
	e.t.Helper()
	var s string
	_ = e.db.QueryRow(`SELECT status FROM orders WHERE id=?`, id).Scan(&s)
	return s
}

// gunStatus 读枪状态。
func (e *scenarioEnv) gunStatus(id int64) string {
	e.t.Helper()
	var s string
	_ = e.db.QueryRow(`SELECT status FROM guns WHERE id=?`, id).Scan(&s)
	return s
}

// ============================================================================
// 场景组 A：充值
// ============================================================================

// TestScenarioRechargeBasic 场景：首次充值自动建钱包 → 余额正确 → 流水正确。
func TestScenarioRechargeBasic(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 初始余额 10000 分（newFundsTestDB 建的），先清零模拟「从未充值过」
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0, frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)

	code, data := e.recharge(5000, "RC-001", "首次充值")
	if code != http.StatusOK {
		t.Fatalf("recharge status=%d body=%v", code, data)
	}
	w := e.wallet()
	if w.Balance != 5000 {
		t.Fatalf("balance=%d want 5000", w.Balance)
	}
	if w.Frozen != 0 {
		t.Fatalf("frozen=%d want 0", w.Frozen)
	}
	e.assertAllInvariants("首次充值")

	// 流水应记 recharge +5000，balance_after=5000
	var kind string
	var amt, after int64
	if err := e.db.QueryRow(`SELECT kind,amount_cents,balance_after FROM wallet_ledgers WHERE biz_no='recharge:1:RC-001'`).
		Scan(&kind, &amt, &after); err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if kind != "recharge" || amt != 5000 || after != 5000 {
		t.Fatalf("ledger kind=%s amt=%d after=%d", kind, amt, after)
	}
}

// TestScenarioRechargeIdempotent 场景：同一 bizNo 重复提交（网络重试）只应到账一次。
func TestScenarioRechargeIdempotent(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)

	code, _ := e.recharge(5000, "RC-IDEM", "第一次")
	if code != http.StatusOK {
		t.Fatalf("first recharge status=%d", code)
	}
	for i := 0; i < 3; i++ {
		code, data := e.recharge(5000, "RC-IDEM", "重试")
		if code != http.StatusOK {
			t.Fatalf("retry %d status=%d body=%v", i, code, data)
		}
		// 幂等命中必须明确告知调用方「这是重复提交」
		if dup, ok := dataOf(t, data)["duplicate"].(bool); !ok || !dup {
			t.Fatalf("retry %d must report duplicate=true, body=%v", i, data)
		}
	}
	w := e.wallet()
	if w.Balance != 5000 {
		t.Fatalf("幂等充值后余额=%d want 5000（重复提交不应重复到账）", w.Balance)
	}
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers WHERE biz_no='recharge:1:RC-IDEM'`).Scan(&n)
	if n != 1 {
		t.Fatalf("流水条数=%d want 1", n)
	}
	e.assertAllInvariants("幂等充值")
}

// TestScenarioRechargeBizNoNamespaceIsolation 场景：两个租户用同一个客户端单号，
// 互不干扰（幂等键必须按租户隔离）。
func TestScenarioRechargeBizNoNamespaceIsolation(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 建租户2 + 用户2
	_, _ = e.db.Exec(`INSERT INTO tenants(id,name,status,created_at) VALUES(2,'租户2','active','2026-12-08T00:00:00Z')`)
	_, _ = e.db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(2,'13800000002','','x','租户2用户','user','active','2026-12-08T00:00:00Z')`)
	_, _ = e.db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status,created_at)
		VALUES(2,2,2,'user','active','2026-12-08T00:00:00Z')`)

	// 租户1 充值（记下充值前余额用于断言）
	var before1 int64
	_ = e.db.QueryRow(`SELECT balance_cents FROM wallets WHERE tenant_id=1 AND tenant_user_id=1`).Scan(&before1)
	if code, d := e.recharge(3000, "SHARED-001", "租户1充值"); code != http.StatusOK {
		t.Fatalf("tenant1 recharge status=%d body=%v", code, d)
	}
	// 租户2 用同一单号充值（超管视角，需指定 tenantId）
	body := `{"tenantId":2,"userId":2,"amountCents":7000,"method":"cash","bizNo":"SHARED-001"}`
	code, d := e.call(e.superSession, http.MethodPost, "/api/wallet/recharge", body)
	if code != http.StatusOK {
		t.Fatalf("tenant2 recharge status=%d body=%v", code, d)
	}
	// 两边都应各自到账
	var b1, b2 int64
	_ = e.db.QueryRow(`SELECT balance_cents FROM wallets WHERE tenant_id=1 AND tenant_user_id=1`).Scan(&b1)
	_ = e.db.QueryRow(`SELECT balance_cents FROM wallets WHERE tenant_id=2 AND tenant_user_id=2`).Scan(&b2)
	if b1 != before1+3000 || b2 != 7000 {
		t.Fatalf("跨租户同单号互相干扰：租户1=%d(期望 %d) 租户2=%d(期望 7000)", b1, before1+3000, b2)
	}
}

// TestScenarioRechargeRejects 场景：金额非法 / 越权 / 目标非充电用户。
func TestScenarioRechargeRejects(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(10000)

	cases := []struct {
		name string
		body string
		want int
	}{
		{"金额为0", `{"userId":1,"amountCents":0,"bizNo":"X1"}`, http.StatusBadRequest},
		{"金额为负", `{"userId":1,"amountCents":-100,"bizNo":"X2"}`, http.StatusBadRequest},
		{"金额超上限", `{"userId":1,"amountCents":99999999999,"bizNo":"X3"}`, http.StatusBadRequest},
		{"幂等单号含非法字符", `{"userId":1,"amountCents":100,"bizNo":"bad biz no!"}`, http.StatusBadRequest},
		{"用户不属于本租户", `{"userId":9999,"amountCents":100,"bizNo":"X4"}`, http.StatusNotFound},
		{"目标是管理员而非充电用户", `{"userId":90,"amountCents":100,"bizNo":"X5"}`, http.StatusForbidden},
	}
	for _, c := range cases {
		code, data := e.call(e.adminSession, http.MethodPost, "/api/wallet/recharge", c.body)
		if code != c.want {
			t.Fatalf("[%s] status=%d want %d body=%v", c.name, code, c.want, data)
		}
	}
	// 充电用户自己不能给自己充值（充值是租户管理员的权限）
	code, _ := e.call(Session{Role: "user", TenantID: 1, TenantUserID: 1, UserID: 1},
		http.MethodPost, "/api/wallet/recharge", `{"userId":1,"amountCents":100,"bizNo":"X6"}`)
	if code != http.StatusForbidden {
		t.Fatalf("普通用户自行充值 status=%d want 403", code)
	}
	e.assertAllInvariants("充值非法输入")
}

// TestScenarioRechargeCrossTenantForbidden 场景：租户管理员不能给别的租户的用户充值。
func TestScenarioRechargeCrossTenantForbidden(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`INSERT INTO tenants(id,name,status,created_at) VALUES(2,'租户2','active','2026-12-08T00:00:00Z')`)
	_, _ = e.db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(2,'13800000002','','x','他人','user','active','2026-12-08T00:00:00Z')`)
	_, _ = e.db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status,created_at)
		VALUES(2,2,2,'user','active','2026-12-08T00:00:00Z')`)

	// 租户1 管理员给租户2 的用户充值 → 必须 404（用户不属于当前租户）
	code, d := e.call(e.adminSession, http.MethodPost, "/api/wallet/recharge",
		`{"userId":2,"amountCents":1000,"bizNo":"X"}`)
	if code != http.StatusNotFound {
		t.Fatalf("跨租户充值 status=%d want 404 body=%v", code, d)
	}
	// 租户2 的钱包不得被创建
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM wallets WHERE tenant_id=2`).Scan(&n)
	if n != 0 {
		t.Fatalf("跨租户充值却创建了租户2的钱包 n=%d", n)
	}
}

// ============================================================================
// 场景组 B：退款
// ============================================================================

// TestScenarioRefundBasic 场景：充值 → 退款 → 余额回退 → 流水正确。
func TestScenarioRefundBasic(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)

	e.recharge(10000, "R1", "充值")
	code, d := e.refund(3000, "F1")
	if code != http.StatusOK {
		t.Fatalf("refund status=%d body=%v", code, d)
	}
	w := e.wallet()
	if w.Balance != 7000 {
		t.Fatalf("退款后余额=%d want 7000", w.Balance)
	}
	e.assertAllInvariants("基础退款")

	// 退款幂等
	code, data := e.refund(3000, "F1")
	if code != http.StatusOK {
		t.Fatalf("refund retry status=%d", code)
	}
	if dup, ok := dataOf(t, data)["duplicate"].(bool); !ok || !dup {
		t.Fatalf("退款重试必须 duplicate=true body=%v", data)
	}
	if e.wallet().Balance != 7000 {
		t.Fatalf("退款幂等失效，余额=%d", e.wallet().Balance)
	}
	e.assertAllInvariants("退款幂等")
}

// TestScenarioRefundRejects 场景：超额退款 / 冻结中退款 / 有未闭合订单时退款。
func TestScenarioRefundRejects(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(10000, "R1", "充值")

	// 超额退款
	code, _ := e.refund(20000, "F-OVER")
	if code != http.StatusConflict {
		t.Fatalf("超额退款 status=%d want 409", code)
	}
	// 退款金额为 0 / 负数
	code, _ = e.refund(0, "F-ZERO")
	if code != http.StatusBadRequest {
		t.Fatalf("零元退款 status=%d want 400", code)
	}
	// 余额被扣成负数不可能（因为退款前检查了余额）
	if e.wallet().Balance != 10000 {
		t.Fatalf("失败退款却改了余额=%d", e.wallet().Balance)
	}
	e.assertAllInvariants("退款非法输入")
}

// TestScenarioRefundBlockedByFreeze 场景：充电中（预扣冻结）不能退款。
//
// 这是上一轮 P1-3 提到的「退款被未闭合订单永久阻塞」的一部分：
// 冻结中的钱已被订单占用，退走会导致结算时透支。
func TestScenarioRefundBlockedByFreeze(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(20000, "R1", "充值")

	code, d := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("startCharge status=%d body=%v", code, d)
	}
	orderID := e.lastOrderID()
	if e.wallet().Frozen != 2000 {
		t.Fatalf("启动后冻结=%d want 2000", e.wallet().Frozen)
	}

	// 有冻结时退款 → 409
	code, _ = e.refund(1000, "F-BLOCK")
	if code != http.StatusConflict {
		t.Fatalf("冻结中退款 status=%d want 409", code)
	}
	// 订单仍在充电 → 退款也应被拒
	code, _ = e.refund(1000, "F-BLOCK2")
	if code != http.StatusConflict {
		t.Fatalf("有未闭合订单时退款 status=%d want 409", code)
	}
	if e.wallet().Balance != 20000 {
		t.Fatalf("被拒的退款却改了余额=%d", e.wallet().Balance)
	}
	e.assertAllInvariants("冻结中退款")

	// 停止充电并结算后 → 退款应放行
	e.stopCharge(e.gunID)
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	e.assertAllInvariants("结算后")
	code, d = e.refund(1000, "F-OK")
	if code != http.StatusOK {
		t.Fatalf("结算后退款应放行 status=%d body=%v", code, d)
	}
	e.assertAllInvariants("结算后退款")
}

// ============================================================================
// 场景组 C：充电全流程
// ============================================================================

// TestScenarioChargeFullLifecycle 场景：启动 → 遥测 → 交易 → 结算 → 余额核对。
func TestScenarioChargeFullLifecycle(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(50000, "R1", "充值")

	code, d := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start status=%d body=%v", code, d)
	}
	orderID := e.lastOrderID()
	if e.orderStatus(orderID) != "charging" {
		t.Fatalf("订单状态=%q want charging", e.orderStatus(orderID))
	}
	if e.gunStatus(e.gunID) != "charging" {
		t.Fatalf("枪状态=%q want charging", e.gunStatus(e.gunID))
	}
	w := e.wallet()
	if w.Frozen != 2000 || w.Balance != 50000 {
		t.Fatalf("启动后余额=%d 冻结=%d", w.Balance, w.Frozen)
	}
	e.assertAllInvariants("启动后")

	// 模拟 0x3B 交易落库（设备网关负责，这里直接写最终态）
	// 10 度电：电费 100*10000/1000=1000 分，服务费 20*10000/1000=200 分 → 1200 分
	_, _ = e.db.Exec(`UPDATE orders SET status='pending_settle',energy_final=1,end_at=?,energy_wh=10000 WHERE id=?`,
		clock.NowString(), orderID)
	_, _ = e.db.Exec(`UPDATE guns SET status='idle' WHERE id=?`, e.gunID)

	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	w = e.wallet()
	if w.Frozen != 0 {
		t.Fatalf("结算后冻结应冲销为 0，实际=%d", w.Frozen)
	}
	if w.Balance != 50000-1200 {
		t.Fatalf("结算后余额=%d want %d", w.Balance, 50000-1200)
	}
	e.assertAllInvariants("结算后")
}

// TestScenarioChargeRejects 场景：余额不足 / 桩离线 / 桩停用 / 枪被占用。
func TestScenarioChargeRejects(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(100)

	// 余额不足（需要 10 元门槛 + 20 元预扣 = 30 元）
	code, d := e.startCharge(e.gunID)
	if code != http.StatusConflict {
		t.Fatalf("余额不足启动 status=%d want 409 body=%v", code, d)
	}
	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&n)
	if n != 0 {
		t.Fatalf("余额不足却建了订单 n=%d", n)
	}
	e.assertAllInvariants("余额不足启动")

	// 桩离线
	e.seedBalance(50000)
	_, _ = e.db.Exec(`UPDATE piles SET status='offline' WHERE id=1`)
	code, _ = e.startCharge(e.gunID)
	if code != http.StatusConflict {
		t.Fatalf("离线桩启动 status=%d want 409", code)
	}
	// 桩被停用
	_, _ = e.db.Exec(`UPDATE piles SET status='online',enabled=0 WHERE id=1`)
	code, _ = e.startCharge(e.gunID)
	if code != http.StatusConflict {
		t.Fatalf("停用桩启动 status=%d want 409", code)
	}
	// 场站停用
	_, _ = e.db.Exec(`UPDATE piles SET enabled=1 WHERE id=1`)
	_, _ = e.db.Exec(`UPDATE stations SET status='disabled' WHERE id=1`)
	code, _ = e.startCharge(e.gunID)
	if code != http.StatusConflict {
		t.Fatalf("停用场站启动 status=%d want 409", code)
	}
	_, _ = e.db.Exec(`UPDATE stations SET status='active' WHERE id=1`)

	// 枪被占用：手动插一笔 charging 订单
	_, _ = e.db.Exec(`INSERT INTO orders(tenant_id,station_id,gun_id,tenant_user_id,status,start_at,created_at)
		VALUES(1,1,?,1,'charging','2026-12-08T00:00:00Z','2026-12-08T00:00:00Z')`, e.gunID)
	code, _ = e.startCharge(e.gunID)
	if code != http.StatusConflict {
		t.Fatalf("枪被占用启动 status=%d want 409", code)
	}
	_, _ = e.db.Exec(`DELETE FROM orders`)
	e.assertAllInvariants("启动拒绝场景")
}

// TestScenarioChargeStopAndSettleIdempotent 场景：停止 → 结算 → 重复结算不重复扣款。
func TestScenarioChargeStopAndSettleIdempotent(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(50000, "R1", "充值")

	e.startCharge(e.gunID)
	orderID := e.lastOrderID()

	code, d := e.stopCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("stop status=%d body=%v", code, d)
	}
	if e.orderStatus(orderID) != "pending_settle" {
		t.Fatalf("停止后订单状态=%q want pending_settle", e.orderStatus(orderID))
	}
	if e.gunStatus(e.gunID) != "idle" {
		t.Fatalf("停止后枪状态=%q want idle", e.gunStatus(e.gunID))
	}
	e.assertAllInvariants("停止后")

	// 结算（0 电量 → 费用 0，预扣应全额解冻）
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	afterFirst := e.wallet()
	// 重复结算：不得二次扣款
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("re-settle: %v", err)
	}
	afterSecond := e.wallet()
	if afterFirst.Balance != afterSecond.Balance || afterFirst.Frozen != afterSecond.Frozen {
		t.Fatalf("重复结算改变了余额：%v -> %v", afterFirst, afterSecond)
	}
	if afterFirst.Frozen != 0 {
		t.Fatalf("结算后冻结应归零，实际=%d", afterFirst.Frozen)
	}
	e.assertAllInvariants("重复结算")
}

// TestScenarioChargeConcurrentPreAuth 场景：同一用户同时在两把枪上启动，
// 预扣不得把同一份余额重复承诺。
func TestScenarioChargeConcurrentPreAuth(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 余额 4000 分：门槛 1000 + 预扣 2000 = 3000。
	// 第一单启动时可用 4000 >= 3000 通过，冻结 2000 后可用余额降到 2000 < 3000，
	// 第二单必须被拒 —— 这正是「同一份余额不得被重复承诺」。
	e.seedBalance(4000)

	code, d := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("第一单应可启动 status=%d body=%v", code, d)
	}
	// 第二单：可用 500 < 3000 → 应拒绝
	code, _ = e.startCharge(e.gunID2)
	if code != http.StatusConflict {
		t.Fatalf("第二单 status=%d want 409（可用余额已被第一单预扣）", code)
	}
	w := e.wallet()
	if w.Frozen != 2000 {
		t.Fatalf("冻结=%d want 2000（只能冻结一笔）", w.Frozen)
	}
	e.assertAllInvariants("并发预扣")
}

// TestScenarioOverdraftLimit 场景：结算允许写负余额 → 订单自动结算完成。
// 启动门槛（可用余额 ≥ 启动金额 + 预扣）与断电阈值照旧生效，只有「结算」放开透支。
func TestScenarioOverdraftLimit(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 先给足启动门槛（1000 + 预扣 2000），启动后再把余额压到 100 分，
	// 模拟「充电期间余额被退款/其它操作花掉」的极端场景。
	e.seedBalance(4000)
	// 场站不配透支额度 → 走全局默认 20000 分（200 元）
	if code, d := e.startCharge(e.gunID); code != http.StatusOK {
		t.Fatalf("startCharge status=%d body=%v", code, d)
	}
	e.seedBalance(100)
	orderID := e.lastOrderID()
	// 100 度电：电费 100×100=10000 分 + 服务费 100×20=2000 分 = 12000 分。
	// 余额只有 100 分，会透支 11900 分，但未超全局默认上限 20000 分 → 应允许透支。
	_, _ = e.db.Exec(`UPDATE orders SET status='pending_settle',energy_final=1,end_at=?,energy_wh=100000 WHERE id=?`,
		clock.NowString(), orderID)
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("透支在额度内应结算成功: %v", err)
	}
	w := e.wallet()
	if w.Balance != 100-12000 {
		t.Fatalf("透支后余额=%d want %d", w.Balance, 100-12000)
	}
	e.assertAllInvariants("额度内透支")

	// 远超旧透支上限（200 元）→ 结算仍应成功，写深度负余额、订单自动结算完成。
	// 这是业务决策：结算允许负余额，不再挂起等人工。启动门槛与断电阈值不受影响。
	e.seedBalance(100)
	_, _ = e.db.Exec(`UPDATE orders SET status='charging',settle_at='',amount_cents=0,realtime_paid_cents=0 WHERE id=?`, orderID)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers WHERE kind='consume'`)
	_, _ = e.db.Exec(`UPDATE orders SET energy_wh=1000000 WHERE id=?`, orderID) // 1000 度 → 100000 分
	_, _ = e.db.Exec(`UPDATE orders SET status='pending_settle',end_at=? WHERE id=?`,
		clock.NowString(), orderID)
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("透支超限应自动结算成功: %v", err)
	}
	if want := 100 - 120000; e.wallet().Balance != int64(want) {
		t.Fatalf("透支结算后余额=%d want %d", e.wallet().Balance, want)
	}
	if e.orderStatus(orderID) != "settled" {
		t.Fatalf("透支结算后订单状态=%q want settled", e.orderStatus(orderID))
	}
	e.assertAllInvariants("透支超限自动结算")

	// 启动门槛不受影响：余额为负时不得启动新订单。
	code, d := e.startCharge(e.gunID2)
	if code != http.StatusConflict {
		t.Fatalf("负余额启动应被拒 status=%d body=%v", code, d)
	}
	e.assertAllInvariants("负余额禁止启动")
}

// TestScenarioReservationAutoStart 场景：预约到点自动启动 → 预扣 → 订单 → 枪占用。
func TestScenarioReservationAutoStart(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(50000, "R1", "充值")

	// 创建预约：启动时间设为过去，模拟到点
	_, _ = e.db.Exec(`UPDATE stations SET default_start_time='00:01' WHERE id=1`)
	body := fmt.Sprintf(`{"stationId":1,"gunId":%d,"userId":%d}`, e.gunID, e.userID)
	code, d := e.call(e.adminSession, http.MethodPost, "/api/reservations", body)
	if code != http.StatusOK {
		t.Fatalf("createReservation status=%d body=%v", code, d)
	}
	// 手动把预约时间拨到过去
	_, _ = e.db.Exec(`UPDATE reservations SET start_at=? WHERE status='pending'`,
		clock.Format2(clock.Now().Add(-time.Minute)))

	e.app.schedulerTick()

	var orderID int64
	if err := e.db.QueryRow(`SELECT id FROM orders ORDER BY id DESC LIMIT 1`).Scan(&orderID); err != nil {
		t.Fatalf("预约未自动启动: %v", err)
	}
	if e.wallet().Frozen != 2000 {
		t.Fatalf("预约启动后冻结=%d want 2000", e.wallet().Frozen)
	}
	if e.gunStatus(e.gunID) != "charging" {
		t.Fatalf("预约启动后枪状态=%q want charging", e.gunStatus(e.gunID))
	}
	var resStatus string
	_ = e.db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "active" {
		t.Fatalf("预约状态=%q want active", resStatus)
	}
	e.assertAllInvariants("预约自动启动")
}

// TestScenarioReservationFailsWhenOffline 场景：预约到点时桩离线 → 预约失败并通知，
// 且不得留下订单或冻结。
func TestScenarioReservationFailsWhenOffline(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(50000, "R1", "充值")

	_, _ = e.db.Exec(`UPDATE stations SET default_start_time='00:01' WHERE id=1`)
	body := fmt.Sprintf(`{"stationId":1,"gunId":%d,"userId":%d}`, e.gunID, e.userID)
	e.call(e.adminSession, http.MethodPost, "/api/reservations", body)
	_, _ = e.db.Exec(`UPDATE reservations SET start_at=? WHERE status='pending'`,
		clock.Format2(clock.Now().Add(-time.Minute)))
	_, _ = e.db.Exec(`UPDATE piles SET status='offline' WHERE id=1`)

	e.app.schedulerTick()

	var n int
	_ = e.db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&n)
	if n != 0 {
		t.Fatalf("桩离线时预约不应建订单 n=%d", n)
	}
	if e.wallet().Frozen != 0 {
		t.Fatalf("桩离线时预约不应冻结余额 frozen=%d", e.wallet().Frozen)
	}
	var resStatus string
	_ = e.db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "failed" {
		t.Fatalf("预约状态=%q want failed", resStatus)
	}
	e.assertAllInvariants("预约离线失败")
}

// TestScenarioWatchdogReapsStaleOrder 场景：桩失联 → 看门狗收口 → 结算 → 枪释放。
func TestScenarioWatchdogReapsStaleOrder(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)
	e.recharge(50000, "R1", "充值")

	e.startCharge(e.gunID)
	orderID := e.lastOrderID()
	// 订单 1 小时前启动，此后无任何遥测
	old := clock.Format2(clock.Now().Add(-time.Hour))
	_, _ = e.db.Exec(`UPDATE orders SET start_at=?,last_report_at='' WHERE id=?`, old, orderID)
	_, _ = e.db.Exec(`UPDATE piles SET status='offline' WHERE id=1`)

	e.app.schedulerTick()

	if s := e.orderStatus(orderID); s != "settled" {
		t.Fatalf("看门狗后订单状态=%q want settled", s)
	}
	if e.gunStatus(e.gunID) != "idle" {
		t.Fatalf("看门狗后枪状态=%q want idle", e.gunStatus(e.gunID))
	}
	if e.wallet().Frozen != 0 {
		t.Fatalf("看门狗结算后冻结应归零 actual=%d", e.wallet().Frozen)
	}
	e.assertAllInvariants("看门狗收口")
}

// TestScenarioReconciliationAlwaysBalances 场景（对账）：
// 跑完一整套充值/退款/充电/结算后，对账差额必须为 0。
func TestScenarioReconciliationAlwaysBalances(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	_, _ = e.db.Exec(`UPDATE wallets SET balance_cents=0,frozen_cents=0 WHERE id=1`)
	_, _ = e.db.Exec(`DELETE FROM wallet_ledgers`)

	// 一整套业务动作
	e.recharge(100000, "RC-A", "充值")
	code, _ := e.startCharge(e.gunID)
	if code != http.StatusOK {
		t.Fatalf("start failed %d", code)
	}
	orderID := e.lastOrderID()
	_, _ = e.db.Exec(`UPDATE orders SET status='pending_settle',energy_final=1,end_at=?,energy_wh=20000 WHERE id=?`,
		clock.NowString(), orderID)
	_, _ = e.db.Exec(`UPDATE guns SET status='idle' WHERE id=?`, e.gunID)
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle: %v", err)
	}
	e.refund(500, "RF-A")

	e.assertAllInvariants("完整业务后")

	// 对账接口：差额必须为 0
	code, data := e.call(e.adminSession, http.MethodGet, "/api/reports/reconciliation", "")
	if code != http.StatusOK {
		t.Fatalf("reconciliation status=%d body=%v", code, data)
	}
	payload := dataOf(t, data)
	rows, _ := payload["rows"].([]any)
	if len(rows) == 0 {
		t.Fatalf("对账无数据 body=%v", data)
	}
	for _, r := range rows {
		row, _ := r.(map[string]any)
		diff, _ := row["diffCents"].(float64)
		if diff != 0 {
			t.Fatalf("对账差额=%v 分，账实不符 row=%v", diff, row)
		}
	}
}
