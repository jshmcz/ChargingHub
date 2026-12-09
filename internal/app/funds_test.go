package app

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/config"
	_ "modernc.org/sqlite"
)

// newFundsTestDB 建一个带钱包/订单/流水的最小业务库。
func newFundsTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, ddl := range []string{
		`CREATE TABLE users(id INTEGER PRIMARY KEY AUTOINCREMENT, phone TEXT NOT NULL UNIQUE, email TEXT NOT NULL DEFAULT '',
			password_hash TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', role TEXT NOT NULL DEFAULT 'user',
			status TEXT NOT NULL DEFAULT 'active', self_registered INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE tenants(id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE tenant_users(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
			role TEXT NOT NULL DEFAULT 'user', status TEXT NOT NULL DEFAULT 'active', created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE wallets(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, tenant_user_id INTEGER NOT NULL,
			balance_cents INTEGER NOT NULL DEFAULT 0, frozen_cents INTEGER NOT NULL DEFAULT 0,
			credit_limit_cents INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'active', updated_at TEXT NOT NULL DEFAULT '',
			UNIQUE(tenant_id, tenant_user_id))`,
		`CREATE TABLE wallet_ledgers(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, wallet_id INTEGER NOT NULL,
			tenant_user_id INTEGER NOT NULL, kind TEXT NOT NULL, amount_cents INTEGER NOT NULL, balance_after INTEGER NOT NULL,
			method TEXT NOT NULL DEFAULT '', voucher_no TEXT NOT NULL DEFAULT '', remark TEXT NOT NULL DEFAULT '',
			operator_id INTEGER NOT NULL DEFAULT 0, biz_no TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT '',
			UNIQUE(tenant_id, biz_no))`,
		`CREATE TABLE stations(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, name TEXT NOT NULL DEFAULT '',
			address TEXT NOT NULL DEFAULT '', area_code TEXT NOT NULL DEFAULT '', area_name TEXT NOT NULL DEFAULT '',
			default_start_time TEXT NOT NULL DEFAULT '22:00', start_threshold_cents INTEGER NOT NULL DEFAULT 5000,
			stop_threshold_cents INTEGER NOT NULL DEFAULT 2000, warn_threshold_cents INTEGER NOT NULL DEFAULT 3000,
			settlement_timeout_hours INTEGER NOT NULL DEFAULT 24, price_cents_per_kwh INTEGER NOT NULL DEFAULT 150,
			service_fee_cents_per_kwh INTEGER NOT NULL DEFAULT 0, loss_percent REAL NOT NULL DEFAULT 0,
			tariff_mode TEXT NOT NULL DEFAULT 'flat', pre_auth_cents INTEGER NOT NULL DEFAULT 0,
			max_overdraft_cents INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'active',
		contact_phone TEXT NOT NULL DEFAULT '', business_hours TEXT NOT NULL DEFAULT '',
		lng REAL NOT NULL DEFAULT 0, lat REAL NOT NULL DEFAULT 0,
		free_minutes INTEGER NOT NULL DEFAULT 0, min_fee_cents INTEGER NOT NULL DEFAULT 0,
		max_fee_cents INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE station_tariffs(id INTEGER PRIMARY KEY AUTOINCREMENT, station_id INTEGER NOT NULL, period_name TEXT NOT NULL DEFAULT '',
			start_time TEXT NOT NULL, end_time TEXT NOT NULL, price_cents_per_kwh INTEGER NOT NULL DEFAULT 150,
			service_fee_cents_per_kwh INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE orders(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, station_id INTEGER NOT NULL,
			gun_id INTEGER NOT NULL, tenant_user_id INTEGER NOT NULL, reservation_id INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'charging', start_at TEXT NOT NULL DEFAULT '', end_at TEXT NOT NULL DEFAULT '',
			settle_at TEXT NOT NULL DEFAULT '', energy_wh INTEGER NOT NULL DEFAULT 0, amount_cents INTEGER NOT NULL DEFAULT 0,
			energy_fee_cents INTEGER NOT NULL DEFAULT 0, service_fee_cents INTEGER NOT NULL DEFAULT 0, tariff_detail TEXT NOT NULL DEFAULT '',
			trade_no TEXT NOT NULL DEFAULT '', pre_auth_cents INTEGER NOT NULL DEFAULT 0,
			pre_auth_released INTEGER NOT NULL DEFAULT 0, energy_final INTEGER NOT NULL DEFAULT 0,
			settle_retry_at TEXT NOT NULL DEFAULT '', settle_attempts INTEGER NOT NULL DEFAULT 0,
			tariff_snapshot TEXT NOT NULL DEFAULT '',
			pile_amount_cents INTEGER NOT NULL DEFAULT 0, stop_reason TEXT NOT NULL DEFAULT '',
			gun_fault_code TEXT NOT NULL DEFAULT '',
			last_report_at TEXT NOT NULL DEFAULT '',
			realtime_paid_cents INTEGER NOT NULL DEFAULT 0, live_amount_cents INTEGER NOT NULL DEFAULT 0,
			realtime_seq INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE energy_snapshots(id INTEGER PRIMARY KEY AUTOINCREMENT, order_id INTEGER NOT NULL,
			at TEXT NOT NULL DEFAULT '', cumulative_wh INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE reservations(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, station_id INTEGER NOT NULL,
			gun_id INTEGER NOT NULL, tenant_user_id INTEGER NOT NULL, start_at TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'pending', created_at TEXT NOT NULL DEFAULT '', started_at TEXT NOT NULL DEFAULT '',
			closed_at TEXT NOT NULL DEFAULT '', postpone_count INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE piles(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, station_id INTEGER NOT NULL,
			device_no TEXT NOT NULL UNIQUE, status TEXT NOT NULL DEFAULT 'pending', enabled INTEGER NOT NULL DEFAULT 1,
			notify_enabled INTEGER NOT NULL DEFAULT 1, last_seen_at TEXT NOT NULL DEFAULT '',
			maintenance_status TEXT NOT NULL DEFAULT 'normal', rated_power_kw REAL NOT NULL DEFAULT 0,
			device_no14 TEXT NOT NULL DEFAULT '', firmware_version TEXT NOT NULL DEFAULT '',
			health INTEGER NOT NULL DEFAULT 100, fault_count INTEGER NOT NULL DEFAULT 0, fault_note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE guns(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, pile_id INTEGER NOT NULL,
			gun_no INTEGER NOT NULL, gun_code TEXT NOT NULL DEFAULT '', qr_token TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'idle', device_status TEXT NOT NULL DEFAULT '',
			fault_code TEXT NOT NULL DEFAULT '', last_report_at TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE notifications(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
			gun_id INTEGER NOT NULL DEFAULT 0, event TEXT NOT NULL, subject TEXT NOT NULL, body TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'queued', error TEXT NOT NULL DEFAULT '',
			sent_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE login_attempts(id INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, scope_key TEXT NOT NULL,
			fail_count INTEGER NOT NULL DEFAULT 0, first_fail_at TEXT NOT NULL DEFAULT '',
			last_fail_at TEXT NOT NULL DEFAULT '', locked_until TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE audit_logs(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL DEFAULT 0,
			operator_id INTEGER NOT NULL DEFAULT 0, operator_role TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL, target TEXT NOT NULL DEFAULT '', detail TEXT NOT NULL DEFAULT '',
			ip TEXT NOT NULL DEFAULT '', ua TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE messages(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL DEFAULT 0,
			user_id INTEGER NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL DEFAULT '',
			read_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE alerts(id INTEGER PRIMARY KEY AUTOINCREMENT, tenant_id INTEGER NOT NULL DEFAULT 0,
			level TEXT NOT NULL DEFAULT 'info', category TEXT NOT NULL DEFAULT '', title TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '', device_no TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'open',
			created_at TEXT NOT NULL DEFAULT '', acked_at TEXT NOT NULL DEFAULT '', acked_by INTEGER NOT NULL DEFAULT 0)`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	// 基础数据：租户1 / 用户1（tenant_user_id=1）/ 钱包1 / 场站1
	_, _ = db.Exec(`INSERT INTO tenants(id,name) VALUES(1,'租户1')`)
	_, _ = db.Exec(`INSERT INTO users(id,phone,name,role,status) VALUES(1,'13800000001','张三','user','active')`)
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(1,1,1,'user','active')`)
	_, _ = db.Exec(`INSERT INTO wallets(id,tenant_id,tenant_user_id,balance_cents) VALUES(1,1,1,10000)`)
	_, _ = db.Exec(`INSERT INTO stations(id,tenant_id,name,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,status)
		VALUES(1,1,'测试场站',100,0,0,'flat','active')`)
	return db
}

func seedOrder(t *testing.T, db *sql.DB, id, tenantID, tuID, stationID, gunID, energyWh int64, status string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,start_at,energy_wh,created_at)
		VALUES(?,?,?,?,?,?,'2026-01-01T00:00:00Z',?,'2026-01-01T00:00:00Z')`,
		id, tenantID, stationID, gunID, tuID, status, energyWh)
	if err != nil {
		t.Fatal(err)
	}
}

// TestSettleRejectsHijackedBizNo 回归（P0-6）：结算幂等单号被「非本订单的消费流水」占用时，
// 必须拒绝结算而不是当成「已结算」直接跳过扣款。
//
// 攻击路径：客户端先发一笔 1 分钱充值，把可预测的「CS+订单号」占住，
// 后续该订单结算命中幂等查询 → 整笔扣款被跳过 → 用户白嫖，账实不符。
func TestSettleRejectsHijackedBizNo(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 订单 7：10 度电，100 分/度 = 1000 分
	seedOrder(t, db, 7, 1, 1, 1, 1, 1000, "charging")
	// 攻击者用充值流水占用了 CS7 这个单号
	_, err := db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'recharge',1,10001,'cash','','',0,'CS7','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}

	err = a.settleOrder(7)
	if err == nil {
		t.Fatalf("settleOrder must fail when CS7 is occupied by a non-consume ledger")
	}
	t.Logf("hijacked biz_no rejected: %v", err)

	// 余额不得被动、订单不得被标记为已结算
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("balance changed on hijacked settle: %d want 10000", balance)
	}
	var status string
	_ = db.QueryRow(`SELECT status FROM orders WHERE id=7`).Scan(&status)
	if status == "settled" {
		t.Fatalf("order was marked settled without charging")
	}
	// 不允许新增消费流水
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers WHERE kind='consume'`).Scan(&n)
	if n != 0 {
		t.Fatalf("consume ledger created despite hijack: n=%d", n)
	}
	t.Log("hijack blocked OK")
}

// TestSettleRejectsForeignWalletConsume 回归（P0-6）：即使对方写的也是 consume 流水，
// 只要钱包/用户不是本订单的，也必须拒绝结算。
func TestSettleRejectsForeignWalletConsume(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 另一个钱包（wallet_id=9 / tenant_user_id=9）
	_, _ = db.Exec(`INSERT INTO wallets(id,tenant_id,tenant_user_id,balance_cents) VALUES(9,1,9,0)`)
	seedOrder(t, db, 8, 1, 1, 1, 1, 1000, "charging")
	_, err := db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,9,9,'consume',-1000,0,'system','','',0,'CS8','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}

	if err = a.settleOrder(8); err == nil {
		t.Fatalf("settleOrder must fail when CS8 belongs to another wallet")
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("balance changed on foreign consume: %d want 10000", balance)
	}
	t.Log("foreign consume ledger rejected OK")
}

// TestSettleIdempotentDoesNotDoubleCharge 回归（P0-6）：命中本订单的消费流水时，
// 只补订单状态，绝不二次扣款。
func TestSettleIdempotentDoesNotDoubleCharge(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	seedOrder(t, db, 9, 1, 1, 1, 1, 1000, "charging")
	_, err := db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'consume',-1000,9000,'system','','',0,'CS9','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}

	if err = a.settleOrder(9); err != nil {
		t.Fatalf("idempotent settle failed: %v", err)
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("idempotent settle changed balance: %d want 10000", balance)
	}
	var status string
	_ = db.QueryRow(`SELECT status FROM orders WHERE id=9`).Scan(&status)
	if status != "settled" {
		t.Fatalf("order status = %s want settled", status)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers WHERE biz_no='CS9'`).Scan(&n)
	if n != 1 {
		t.Fatalf("consume ledger duplicated: n=%d", n)
	}
	t.Log("idempotent settle OK")
}

// TestClientBizNoCannotOccupySettlementNamespace 回归（P0-6）：
// 客户端提供的幂等单号必须被加上「类型:租户ID:」前缀，
// 因此不可能占用服务端结算用的「CS+订单号」命名空间。
func TestClientBizNoCannotOccupySettlementNamespace(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	got, err := a.normalizeBizNo("recharge", 1, "CS7")
	if err != nil {
		t.Fatal(err)
	}
	if got == "CS7" {
		t.Fatalf("client bizNo was used verbatim: %s", got)
	}
	if got != "recharge:1:CS7" {
		t.Fatalf("unexpected normalized bizNo: %s", got)
	}
	// 非法字符必须被拒
	if _, err = a.normalizeBizNo("recharge", 1, "CS7'; DROP TABLE wallet_ledgers;--"); err == nil {
		t.Fatalf("dangerous bizNo accepted")
	}
	// 超长必须被拒
	if _, err = a.normalizeBizNo("recharge", 1, strings.Repeat("a", 65)); err == nil {
		t.Fatalf("over-long bizNo accepted")
	}
	// 退款与充值不得共用命名空间
	rf, err := a.normalizeBizNo("refund", 1, "X1")
	if err != nil {
		t.Fatal(err)
	}
	rc, err := a.normalizeBizNo("recharge", 1, "X1")
	if err != nil {
		t.Fatal(err)
	}
	if rf == rc {
		t.Fatalf("recharge/refund share namespace: %s", rf)
	}
	// 不同租户不得共用命名空间
	t2, err := a.normalizeBizNo("recharge", 2, "X1")
	if err != nil {
		t.Fatal(err)
	}
	if rc == t2 {
		t.Fatalf("cross-tenant share namespace: %s", rc)
	}
	t.Log("client bizNo namespace isolation OK")
}

// TestWalletMutationAtomicity 回归（P0-7）：流水与余额必须同事务。
// 退款超额被拒时，**不得留下任何流水**，余额也不得变化。
//
// 早期实现是两条各自自动提交的 Exec：余额守卫失败后流水已经提交，
// 账实不符且用同一 bizNo 重试会被幂等查询当成重复提交，余额永远补不上。
func TestWalletMutationAtomicity(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 余额 10000 分，退款 20000 分 → 超额，必须 409 且不留流水
	body := `{"userId":1,"amountCents":20000,"method":"cash","bizNo":"RF-ATOMIC-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/refund", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.refund(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("overdraft refund status=%d want 409, body=%s", rr.Code, rr.Body.String())
	}

	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers`).Scan(&n)
	if n != 0 {
		t.Fatalf("failed refund left %d ledger rows (must be 0)", n)
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("balance changed on failed refund: %d want 10000", balance)
	}
	t.Log("refund atomicity OK")
}

// TestWalletMutationIdempotentNoDoubleCharge 回归（P0-7）：同一 bizNo 重复提交只生效一次。
func TestWalletMutationIdempotentNoDoubleCharge(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	body := `{"userId":1,"amountCents":5000,"method":"cash","bizNo":"RC-IDEM-1"}`
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/wallet/recharge", strings.NewReader(body))
		req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
		rr := httptest.NewRecorder()
		a.recharge(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("recharge #%d status=%d body=%s", i, rr.Code, rr.Body.String())
		}
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 15000 {
		t.Fatalf("idempotent recharge balance=%d want 15000", balance)
	}
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers`).Scan(&n)
	if n != 1 {
		t.Fatalf("idempotent recharge created %d ledgers want 1", n)
	}
	t.Log("recharge idempotency OK")
}

// TestWalletRechargeCreatesWalletAtomically 回归（P0-7）：用户首次充值时钱包与流水必须一起建成，
// 不能出现「有流水没钱包」的孤儿记录。
func TestWalletRechargeCreatesWalletAtomically(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 删掉钱包，模拟「用户还没充值过」
	_, _ = db.Exec(`DELETE FROM wallets WHERE id=1`)
	// 新增一个没有钱包的租户用户
	_, _ = db.Exec(`INSERT INTO users(id,phone,name,role,status) VALUES(2,'13800000002','李四','user','active')`)
	_, _ = db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status) VALUES(2,1,2,'user','active')`)

	body := `{"userId":2,"amountCents":3000,"method":"cash","bizNo":"RC-NEW-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/recharge", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.recharge(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("recharge status=%d body=%s", rr.Code, rr.Body.String())
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE tenant_id=1 AND tenant_user_id=2`).Scan(&balance)
	if balance != 3000 {
		t.Fatalf("new wallet balance=%d want 3000", balance)
	}
	// 流水的 balance_after 必须与最终余额一致
	var after int64
	_ = db.QueryRow(`SELECT balance_after FROM wallet_ledgers WHERE tenant_user_id=2`).Scan(&after)
	if after != 3000 {
		t.Fatalf("ledger balance_after=%d want 3000", after)
	}
	t.Log("first-recharge wallet creation OK")
}

// TestWalletMutationRollsBackOnBalanceFailure 回归（P0-7，区分新旧实现的关键用例）：
// 余额更新阶段失败时，已写入的流水必须一并回滚。
//
// 旧实现是两条各自自动提交的 Exec（先 INSERT 流水、再 UPDATE 余额），
// 中间任何一步失败都会留下「流水已写、余额没动」的账实不符，
// 而且用同一 bizNo 重试会被幂等查询当成重复提交 —— 余额永远补不上，只能人工改库。
// 这里用触发器强制余额 UPDATE 失败来复现该场景。
func TestWalletMutationRollsBackOnBalanceFailure(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 让 wallets 的 UPDATE 一律失败
	_, err := db.Exec(`CREATE TRIGGER boom_wallet_update BEFORE UPDATE ON wallets
		BEGIN SELECT RAISE(ABORT, 'simulated wallet update failure'); END`)
	if err != nil {
		t.Fatal(err)
	}

	body := `{"userId":1,"amountCents":5000,"method":"cash","bizNo":"RC-ROLLBACK-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/recharge", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.recharge(rr, req)
	if rr.Code == http.StatusOK {
		t.Fatalf("recharge must fail when balance update fails, body=%s", rr.Body.String())
	}

	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers`).Scan(&n)
	if n != 0 {
		t.Fatalf("ledger survived a failed balance update: %d rows (must be 0)", n)
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("balance changed on failed recharge: %d want 10000", balance)
	}
	t.Log("wallet mutation rollback OK")
}

// TestWalletMutationRejectsNegativeBalance 回归（P0-7）：余额守卫必须阻止把余额扣成负数。
func TestWalletMutationRejectsNegativeBalance(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	a := &App{DB: db}

	// 余额 10000，退款 12000 → 超额
	body := `{"userId":1,"amountCents":12000,"method":"cash","bizNo":"RF-NEG-1"}`
	req := httptest.NewRequest(http.MethodPost, "/api/wallet/refund", strings.NewReader(body))
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.refund(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("overdraft refund status=%d want 409, body=%s", rr.Code, rr.Body.String())
	}
	var balance int64
	_ = db.QueryRow(`SELECT balance_cents FROM wallets WHERE id=1`).Scan(&balance)
	if balance != 10000 {
		t.Fatalf("balance went negative: %d", balance)
	}
	t.Log("negative balance guard OK")
}

// TestLedgerGlobalUniqueMigration 回归（P0-8）：真实旧库的 wallet_ledgers 用的是
// 表级内联 `biz_no TEXT NOT NULL UNIQUE`（SQLite 表现为 sqlite_autoindex_* 自动索引，
// 其 sqlite_master.sql 为 NULL）。走 OpenDB 后全局唯一约束必须被移除，
// 且迁移后同租户内重复 biz_no 会被拒绝、跨租户同号可共存。
func TestLedgerGlobalUniqueMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "charginghub.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	// 旧形态：biz_no 全局唯一（内联 UNIQUE）
	_, err = db.Exec(`CREATE TABLE wallet_ledgers (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  wallet_id INTEGER NOT NULL,
  tenant_user_id INTEGER NOT NULL,
  kind TEXT NOT NULL,
  amount_cents INTEGER NOT NULL,
  balance_after INTEGER NOT NULL,
  method TEXT NOT NULL DEFAULT '',
  voucher_no TEXT NOT NULL DEFAULT '',
  remark TEXT NOT NULL DEFAULT '',
  operator_id INTEGER NOT NULL DEFAULT 0,
  biz_no TEXT NOT NULL,
  created_at TEXT NOT NULL,
  UNIQUE(biz_no))`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'recharge',1000,1000,'cash','','',0,'RF001','2026-01-01T00:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}

	// 迁移前先坐实「旧检测方式是死代码」这个根因：
	// 内联 UNIQUE 在 SQLite 里表现为 sqlite_autoindex_* 自动索引，
	// 它在 sqlite_master 里的 sql 为 NULL —— 早期实现用 `sql IS NOT NULL` 过滤，
	// 恰好把唯一能证明「全局唯一」的那一行过滤掉了。
	var autoIdxSQL sql.NullString
	var autoIdxName string
	err = db.QueryRow(`SELECT name, sql FROM sqlite_master WHERE type='index' AND tbl_name='wallet_ledgers' ORDER BY name`).Scan(&autoIdxName, &autoIdxSQL)
	if err != nil {
		t.Fatal(err)
	}
	_ = autoIdxName
	if autoIdxSQL.Valid {
		t.Fatalf("expected inline UNIQUE to become an autoindex with NULL sql, got %q", autoIdxSQL.String)
	}
	// 而 pragma_index_list 能看见它，并且是唯一的
	legacyVisible, err := ledgerHasGlobalBizNoUnique(db)
	if err != nil {
		t.Fatal(err)
	}
	if !legacyVisible {
		t.Fatalf("pragma-based detection must see the inline UNIQUE autoindex")
	}
	fmt.Println("[legacy ledger db] inline UNIQUE -> autoindex(sql IS NULL); pragma detection sees it")

	db.Close()

	db2, err := OpenDB(config.Config{DBPath: path, SecretKey: "test-secret-key-for-migration-only"})
	if err != nil {
		t.Fatalf("OpenDB on legacy db failed: %v", err)
	}
	defer db2.Close()

	// 全局唯一必须已被移除
	global, err := ledgerHasGlobalBizNoUnique(db2)
	if err != nil {
		t.Fatal(err)
	}
	if global {
		t.Fatalf("global biz_no unique index still present after migration")
	}
	// 旧数据保留
	var n int
	_ = db2.QueryRow(`SELECT COUNT(*) FROM wallet_ledgers WHERE biz_no='RF001'`).Scan(&n)
	if n != 1 {
		t.Fatalf("legacy ledger row lost: n=%d", n)
	}
	// 租户内唯一仍然生效
	if _, err = db2.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'recharge',100,1100,'cash','','',0,'RF001','2026-01-01T00:00:00Z')`); err == nil {
		t.Fatalf("duplicate biz_no inside same tenant was accepted after migration")
	}
	// 跨租户同号可共存
	if _, err = db2.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(2,2,2,'recharge',100,100,'cash','','',0,'RF001','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatalf("cross-tenant same biz_no rejected after migration: %v", err)
	}
	fmt.Println("[legacy ledger db] global unique removed, tenant-scoped unique enforced")
	t.Log("ledger unique migration OK")
}
