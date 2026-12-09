package app

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jshmcz/ChargingHub/internal/config"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  phone TEXT NOT NULL UNIQUE,
  email TEXT NOT NULL DEFAULT '',
  password_hash TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  role TEXT NOT NULL DEFAULT 'user',
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tenants (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tenant_users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL,
  role TEXT NOT NULL DEFAULT 'user',
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL,
  UNIQUE(tenant_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_tenant_users_user ON tenant_users(user_id);
CREATE TABLE IF NOT EXISTS wallets (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  tenant_user_id INTEGER NOT NULL,
  balance_cents INTEGER NOT NULL DEFAULT 0,
  -- frozen_cents：已被「启动充电」预扣冻结的金额。
  -- 可用余额 = balance_cents - frozen_cents。
  -- 冻结期间这笔钱既不能再用于别的预扣，也不能被退款带走；
  -- 结算时按实际消费冲销，多余部分解冻。
  frozen_cents INTEGER NOT NULL DEFAULT 0,
  -- credit_limit_cents：本租户允许的最大透支额度（分）。
  -- 0 表示沿用全局默认 settleOverdraftLimitCents。
  credit_limit_cents INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'active',
  updated_at TEXT NOT NULL,
  UNIQUE(tenant_id, tenant_user_id)
);
CREATE TABLE IF NOT EXISTS wallet_ledgers (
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
  UNIQUE(tenant_id, biz_no)
);
CREATE INDEX IF NOT EXISTS idx_ledgers_wallet ON wallet_ledgers(wallet_id, id);
CREATE TABLE IF NOT EXISTS stations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  address TEXT NOT NULL DEFAULT '',
  area_code TEXT NOT NULL DEFAULT '',
  area_name TEXT NOT NULL DEFAULT '',
  default_start_time TEXT NOT NULL DEFAULT '22:00',
  start_threshold_cents INTEGER NOT NULL DEFAULT 5000,
  stop_threshold_cents INTEGER NOT NULL DEFAULT 2000,
  warn_threshold_cents INTEGER NOT NULL DEFAULT 3000,
  settlement_timeout_hours INTEGER NOT NULL DEFAULT 24,
  price_cents_per_kwh INTEGER NOT NULL DEFAULT 150,
  service_fee_cents_per_kwh INTEGER NOT NULL DEFAULT 0,
  loss_percent REAL NOT NULL DEFAULT 0,
  tariff_mode TEXT NOT NULL DEFAULT 'flat',
  -- pre_auth_cents：启动充电时从钱包预扣（冻结）的金额（分）。
  -- 0 表示本场站不预扣，保持原有行为。
  pre_auth_cents INTEGER NOT NULL DEFAULT 0,
  -- max_overdraft_cents：本场站允许的最大透支额度（分），0 表示沿用全局默认。
  max_overdraft_cents INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_stations_tenant ON stations(tenant_id);
CREATE TABLE IF NOT EXISTS station_tariffs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  station_id INTEGER NOT NULL,
  period_name TEXT NOT NULL DEFAULT '',
  start_time TEXT NOT NULL,
  end_time TEXT NOT NULL,
  price_cents_per_kwh INTEGER NOT NULL DEFAULT 150,
  service_fee_cents_per_kwh INTEGER NOT NULL DEFAULT 0,
  enabled INTEGER NOT NULL DEFAULT 1,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_tariffs_station ON station_tariffs(station_id, id);
CREATE TABLE IF NOT EXISTS piles (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  station_id INTEGER NOT NULL,
  device_no TEXT NOT NULL UNIQUE,
  -- status 是「设备连通状态」，只有三个取值：pending（从未接入）/ online（心跳正常）/ offline（心跳超时）。
  -- 仅由设备网关（0x01 登录、0x03 心跳）与离线巡检写入，运营侧不得手工修改。
  status TEXT NOT NULL DEFAULT 'pending',
  -- enabled 是「运营启用状态」：1=启用（可扫码、可下单），0=停用（拒绝新的充电启动）。
  -- 与设备在线状态完全解耦，停用某桩不影响它继续上报心跳。
  enabled INTEGER NOT NULL DEFAULT 1,
  notify_enabled INTEGER NOT NULL DEFAULT 1,
  last_seen_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_piles_station ON piles(station_id);
CREATE TABLE IF NOT EXISTS guns (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  pile_id INTEGER NOT NULL,
  gun_no INTEGER NOT NULL,
  gun_code TEXT NOT NULL DEFAULT '',
  qr_token TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'idle',
  created_at TEXT NOT NULL,
  UNIQUE(pile_id, gun_no),
  UNIQUE(gun_code),
  UNIQUE(qr_token)
);
CREATE INDEX IF NOT EXISTS idx_guns_pile ON guns(pile_id);
CREATE TABLE IF NOT EXISTS reservations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  station_id INTEGER NOT NULL,
  gun_id INTEGER NOT NULL,
  tenant_user_id INTEGER NOT NULL,
  start_at TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL,
  started_at TEXT NOT NULL DEFAULT '',
  closed_at TEXT NOT NULL DEFAULT '',
  postpone_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_res_pending ON reservations(status, start_at);
CREATE TABLE IF NOT EXISTS orders (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  station_id INTEGER NOT NULL,
  gun_id INTEGER NOT NULL,
  tenant_user_id INTEGER NOT NULL,
  reservation_id INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'charging',
  start_at TEXT NOT NULL,
  end_at TEXT NOT NULL DEFAULT '',
  settle_at TEXT NOT NULL DEFAULT '',
  energy_wh INTEGER NOT NULL DEFAULT 0,
  amount_cents INTEGER NOT NULL DEFAULT 0,
  energy_fee_cents INTEGER NOT NULL DEFAULT 0,
  service_fee_cents INTEGER NOT NULL DEFAULT 0,
  tariff_detail TEXT NOT NULL DEFAULT '',
  trade_no TEXT NOT NULL DEFAULT '',
  -- tariff_snapshot：建单瞬间冻结的费率快照（JSON）。
  -- 结算时必须用这份快照，而不是读场站当前费率 ——
  -- 否则充电期间改价会追溯影响进行中的订单（用户按 1.5 元/度启动、
  -- 期间场站涨到 2.0 元/度，这笔已充的订单被按 2.0 元结算）。
  -- 快照同时冻结分时时段表，运营中途调整尖峰平谷也不影响已开始的订单。
  -- 老订单没有快照（空串），结算时回退到场站当前费率，保持向后兼容。
  tariff_snapshot TEXT NOT NULL DEFAULT '',
  -- pre_auth_cents：本单启动时预扣冻结的金额（分）。
  pre_auth_cents INTEGER NOT NULL DEFAULT 0,
  -- pre_auth_released：预扣是否已冲销（结算或作废时置 1），保证不会重复解冻。
  pre_auth_released INTEGER NOT NULL DEFAULT 0,
  -- energy_final：电是否已由桩端确认为终值（0x3B 交易记录到达时置 1）。
  -- 0 = 尚未收到桩端终值（用户手动停止后等 0x3B 补报、或桩端失联）；
  -- 1 = 0x3B 已到达，energy_wh 是桩端权威终值，可以立即结算。
  -- 结算调度据此区分「已确认终值」与「等待确认」，避免用未确认的遥测值结算。
  energy_final INTEGER NOT NULL DEFAULT 0,
  -- settle_retry_at：结算失败后的下次重试时间。
  -- 结算失败（如透支超限）时订单留在待结算，调度器每轮都会重试；
  -- 没有退避就会每 10 秒刷一次错误日志。这里记录下次可重试的时间。
  settle_retry_at TEXT NOT NULL DEFAULT '',
  -- settle_attempts：结算失败次数，用于指数退避计算下次重试间隔。
  settle_attempts INTEGER NOT NULL DEFAULT 0,
  last_report_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_orders_status ON orders(status, end_at);
CREATE TABLE IF NOT EXISTS energy_snapshots (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  order_id INTEGER NOT NULL,
  at TEXT NOT NULL,
  cumulative_wh INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_snapshots_order ON energy_snapshots(order_id, id);
CREATE TABLE IF NOT EXISTS sessions (
  token TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL,
  tenant_id INTEGER NOT NULL DEFAULT 0,
  tenant_user_id INTEGER NOT NULL DEFAULT 0,
  role TEXT NOT NULL,
  device_id TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  ua TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  last_active TEXT NOT NULL,
  expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE TABLE IF NOT EXISTS smtp_configs (
  tenant_id INTEGER PRIMARY KEY,
  host TEXT NOT NULL DEFAULT '',
  port INTEGER NOT NULL DEFAULT 587,
  username TEXT NOT NULL DEFAULT '',
  password_enc TEXT NOT NULL DEFAULT '',
  from_addr TEXT NOT NULL DEFAULT '',
  encryption TEXT NOT NULL DEFAULT 'starttls',
  enabled INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS notifications (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL,
  user_id INTEGER NOT NULL DEFAULT 0,
  event TEXT NOT NULL,
  subject TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  gun_id INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'queued',
  error TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  sent_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_notify_tenant ON notifications(tenant_id, id);
CREATE TABLE IF NOT EXISTS device_commands (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  device_no TEXT NOT NULL,
  gun_no INTEGER NOT NULL DEFAULT 0,
  gun_code TEXT NOT NULL DEFAULT '',
  command TEXT NOT NULL,
  payload TEXT NOT NULL DEFAULT '',
  -- trade_no 是 START 指令携带的交易流水号（BCD 32 位）。
  -- 0x33 应答带同一个流水号，用它才能把应答精确匹配到那一条指令；
  -- 只按「该设备最新一条 pending」匹配会在同一桩同一枪并发启机时张冠李戴。
  trade_no TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL,
  acked_at TEXT NOT NULL DEFAULT '',
  -- expires_at 指令有效期：超时未送达的指令不再补发。
  -- 早期实现里 pending 指令永久有效，桩几小时后恢复联网就会执行
  -- 用户早已离开车位时下的「启动」指令，凭空开充并扣费。
  expires_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_devcmd_device ON device_commands(device_no, status);
-- order_anomalies 记录「平台账面」与「桩端上报」不一致的异常。
-- 现场最常见的问题是「桩屏显示 35.00 元、平台账单 33.20 元」，
-- 早期这类差异只写 stdout，容器重启或日志轮转后即丢失，无法对账。
CREATE TABLE IF NOT EXISTS order_anomalies (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  order_id INTEGER NOT NULL,
  device_no TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  reported_wh INTEGER NOT NULL DEFAULT 0,
  booked_wh INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_anomaly_order ON order_anomalies(order_id, id);
CREATE TABLE IF NOT EXISTS platform_configs (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);
-- login_attempts 记录登录失败次数与锁定状态。
--
-- 两个维度各一行：
--   scope='user' scope_key=归一化后的登录名（手机号或邮箱）
--   scope='ip'   scope_key=来源 IP
--
-- 为什么用「登录名」而不是 userID 做计数键：
-- 若用 userID，攻击者探测不存在的账号时永远计不到失败次数，
-- 「账号存在」与「账号不存在」的响应就有了可区分的差异 —— 这本身就是一条枚举信道。
-- 用登录名做键后，两种情况走完全相同的代码路径与耗时，无法区分。
CREATE TABLE IF NOT EXISTS login_attempts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  scope TEXT NOT NULL,
  scope_key TEXT NOT NULL,
  fail_count INTEGER NOT NULL DEFAULT 0,
  first_fail_at TEXT NOT NULL DEFAULT '',
  last_fail_at TEXT NOT NULL DEFAULT '',
  locked_until TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_login_attempts ON login_attempts(scope, scope_key);
`

func OpenDB(cfg config.Config) (*sql.DB, error) {
	if dir := filepath.Dir(cfg.DBPath); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)", filepath.ToSlash(cfg.DBPath))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	if err = migrateColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate columns: %w", err)
	}
	if err = migrateUserEmailUnique(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate user email unique: %w", err)
	}
	if err = seedSuperAdmin(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// migrateColumns 为旧库补齐新增列，SQLite 的 CREATE TABLE IF NOT EXISTS 不会改已存在的表。
func migrateColumns(db *sql.DB) error {
	adds := []struct{ table, col, def string }{
		{"stations", "area_code", "TEXT NOT NULL DEFAULT ''"},
		{"stations", "area_name", "TEXT NOT NULL DEFAULT ''"},
		{"guns", "gun_code", "TEXT NOT NULL DEFAULT ''"},
		{"guns", "qr_token", "TEXT NOT NULL DEFAULT ''"},
		{"device_commands", "gun_code", "TEXT NOT NULL DEFAULT ''"},
		{"device_commands", "trade_no", "TEXT NOT NULL DEFAULT ''"},
		{"device_commands", "expires_at", "TEXT NOT NULL DEFAULT ''"},
		{"piles", "notify_enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"piles", "enabled", "INTEGER NOT NULL DEFAULT 1"},
		{"notifications", "gun_id", "INTEGER NOT NULL DEFAULT 0"},
		{"stations", "service_fee_cents_per_kwh", "INTEGER NOT NULL DEFAULT 0"},
		{"stations", "loss_percent", "REAL NOT NULL DEFAULT 0"},
		{"stations", "tariff_mode", "TEXT NOT NULL DEFAULT 'flat'"},
		{"orders", "energy_fee_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "service_fee_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "tariff_detail", "TEXT NOT NULL DEFAULT ''"},
		{"orders", "trade_no", "TEXT NOT NULL DEFAULT ''"},
		// 建单时冻结的费率快照（电价/服务费/损耗率/分时时段表）
		{"orders", "tariff_snapshot", "TEXT NOT NULL DEFAULT ''"},
		{"reservations", "postpone_count", "INTEGER NOT NULL DEFAULT 0"},
		// 余额预扣/冻结
		{"wallets", "frozen_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"wallets", "credit_limit_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"stations", "pre_auth_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"stations", "max_overdraft_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "pre_auth_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "pre_auth_released", "INTEGER NOT NULL DEFAULT 0"},
		// 电量终值标记：0x3B 到达后置 1，结算调度据此立即结算。
		{"orders", "energy_final", "INTEGER NOT NULL DEFAULT 0"},
		// 结算失败重试退避
		{"orders", "settle_retry_at", "TEXT NOT NULL DEFAULT ''"},
		{"orders", "settle_attempts", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, a := range adds {
		exists, err := columnExists(db, a.table, a.col)
		if err != nil {
			return err
		}
		if !exists {
			if _, err = db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", a.table, a.col, a.def)); err != nil {
				return err
			}
		}
	}
	// gun_code / qr_token 的唯一索引（旧库可能没有）
	_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_guns_code ON guns(gun_code)`)
	_, _ = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_guns_token ON guns(qr_token)`)
	// 升级前遗留的 pending 指令：给它们补一个有效期，
	// 否则「桩几小时后恢复联网就执行用户早已离开的启机指令」这个老问题
	// 会通过历史数据继续存在。
	_, _ = db.Exec(`UPDATE device_commands SET expires_at=? WHERE status='pending' AND (expires_at='' OR expires_at IS NULL)`,
		time.Now().Add(time.Hour).Format(time.RFC3339))
	// wallet_ledgers.biz_no 原为全局唯一：租户 A 抢先占用某单号后，
	// 租户 B 的同号退款会命中幂等查询而被「吞掉」（用户实际收不到钱）。
	// 改为租户内唯一。旧库的表级 UNIQUE 无法用 ALTER 改掉，需要重建表。
	if err := migrateLedgerBizNoUnique(db); err != nil {
		return err
	}
	// piles.status 历史上被运营侧写入过 'active'/'disabled' 等运营态取值，
	// 与设备网关写入的 'online'/'offline' 混在同一列，导致两端前端互相覆盖。
	// 现在把运营态拆到独立的 enabled 列，status 只保留设备连通状态。
	if err := migratePileStatusSemantics(db); err != nil {
		return err
	}
	// piles.secret 是历史遗留字段：云快充 V1.6 登录帧（0x01）不含设备密钥，
	// 网关也不做 secret 比对，这个字段从来没有任何协议含义。直接删列。
	if err := migrateDropPileSecret(db); err != nil {
		return err
	}
	return nil
}

// migrateUserEmailUnique 给 users.email 建唯一索引（部分唯一：只约束非空邮箱）。
//
// 为什么需要：
//
//  1. users.email 原本没有任何唯一约束，同一个邮箱可以被多个账号占用。
//  2. 登录查询是 `WHERE phone=? OR email=?`，命中哪一行取决于 SQLite 的执行计划，
//     邮箱重复时可能登录到**别人**的账号上 —— 这是直接的越权。
//
// 为什么用部分唯一索引（WHERE email <> ''）：
// email 允许为空串（多数用户不填邮箱），普通 UNIQUE 会让第二个空邮箱用户
// 直接建不上索引。SQLite 的部分索引只约束满足条件的行，正好匹配这个语义。
//
// 存量数据处理：若库里已有重复邮箱，先把「除最早注册者之外」的重复邮箱清空
// （清空而不是删号：用户仍能用手机号登录，不至于把人踢出系统），
// 再建索引。建索引前先做去重，避免 UNIQUE 约束失败导致启动失败。
func migrateUserEmailUnique(db *sql.DB) error {
	// 先检查是否已有重复邮箱。
	dupRows, err := db.Query(`SELECT email, COUNT(*) FROM users
		WHERE email<>'' GROUP BY email HAVING COUNT(*)>1`)
	if err != nil {
		return err
	}
	var dupEmails []string
	for dupRows.Next() {
		var e string
		var n int
		if err = dupRows.Scan(&e, &n); err == nil {
			dupEmails = append(dupEmails, e)
		}
	}
	dupRows.Close()
	if err = dupRows.Err(); err != nil {
		return err
	}
	for _, email := range dupEmails {
		// 保留 id 最小的那个（最早注册者），其余的邮箱清空。
		_, err = db.Exec(`UPDATE users SET email='' WHERE email=? AND id NOT IN (
			SELECT MIN(id) FROM users WHERE email=?)`, email, email)
		if err != nil {
			return err
		}
		appLog.Printf("migrate: duplicate email %q cleared on non-original accounts", email)
	}
	// 部分唯一索引：只约束非空邮箱。
	if _, err = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_unique
		ON users(email) WHERE email<>''`); err != nil {
		return err
	}
	return nil
}

// migrateDropPileSecret 删除 piles.secret 列。
//
// 云快充 V1.6 的登录帧只有桩编号与 CRC，没有设备密钥概念；
// 早期实现生成的 secret 既不参与鉴权、也不回传给桩端，
// 只是一直躺在库里被接口回显，容易让人误以为桩端需要配置它。
//
// 该列是 NOT NULL 且无默认值，若只改代码不删列，旧库的 INSERT 会因缺列报错，
// 因此必须真正 DROP COLUMN。SQLite 3.35+ 支持该语法。
func migrateDropPileSecret(db *sql.DB) error {
	exists, err := columnExists(db, "piles", "secret")
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if _, err = db.Exec(`ALTER TABLE piles DROP COLUMN secret`); err != nil {
		return fmt.Errorf("drop piles.secret: %w", err)
	}
	return nil
}

// migratePileStatusSemantics 归一 piles.status 的历史脏数据。
//
// 旧库里 status 可能出现 'active'/'disabled'/'idle' 等运营侧写入的取值，
// 这些都不是设备连通状态。迁移规则：
//   - 'disabled' → 运营态停用（enabled=0），设备态回落为 pending（未接入）
//   - 'active'    → 运营态启用（enabled=1），设备态回落为 pending
//   - 其它非 pending/online/offline 的值 → 设备态回落为 pending
//   - pending/online/offline → 保持不变（可能是网关真实写入的）
//
// 设备态回落为 pending 而非 offline，是因为这些桩很可能实际在线，
// 下一次心跳（0x01/0x03）会立即把它纠正成 online。
func migratePileStatusSemantics(db *sql.DB) error {
	if _, err := db.Exec(`UPDATE piles SET enabled=0,status='pending' WHERE status='disabled'`); err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE piles SET enabled=1,status='pending' WHERE status='active'`); err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE piles SET status='pending'
		WHERE status NOT IN ('pending','online','offline') AND status<>''`); err != nil {
		return err
	}
	return nil
}

// migrateLedgerBizNoUnique 把 wallet_ledgers 的 biz_no 唯一约束从全局改为租户内。
// 做法：建新表 → 拷贝数据 → 换名。SQLite 的 ALTER TABLE 不支持改约束，只能重建。
//
// 检测方式必须是 pragma_index_list 读真实索引，而不是扫描 sqlite_master.sql：
// 历史 schema 用的是表级内联约束 `biz_no TEXT NOT NULL UNIQUE`，SQLite 把它实现成
// 自动索引 sqlite_autoindex_wallet_ledgers_1，而自动索引的 sqlite_master.sql 为 NULL。
// 早期实现用 `AND sql IS NOT NULL` 过滤索引定义文本，恰好把唯一能证明「全局唯一」的
// 那一行过滤掉了 —— 检测永远返回「无需迁移」，真实旧库上的全局唯一约束从未被移除，
// 跨租户撞号依然会直接失败，上一轮「biz_no 租户化」的修复在生产库上从未生效。
func migrateLedgerBizNoUnique(db *sql.DB) error {
	global, err := ledgerHasGlobalBizNoUnique(db)
	if err != nil {
		return err
	}
	if !global {
		return nil
	}
	// 重建前先确认同租户内没有重复 biz_no。
	// 全局唯一下同租户内不可能重复，但历史数据可能被人工改过；
	// 若有重复，INSERT ... SELECT 会撞新表的唯一约束，让 OpenDB 直接失败、服务起不来。
	dup, err := duplicateLedgerBizNo(db)
	if err != nil {
		return err
	}
	if dup != "" {
		return fmt.Errorf("迁移 wallet_ledgers 唯一约束失败：租户内存在重复 biz_no %q，请先人工清理", dup)
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	steps := []string{
		`CREATE TABLE wallet_ledgers_new (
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
  UNIQUE(tenant_id, biz_no)
)`,
		`INSERT INTO wallet_ledgers_new SELECT id,tenant_id,wallet_id,tenant_user_id,kind,amount_cents,
  balance_after,method,voucher_no,remark,operator_id,biz_no,created_at FROM wallet_ledgers`,
		`DROP TABLE wallet_ledgers`,
		`ALTER TABLE wallet_ledgers_new RENAME TO wallet_ledgers`,
		`CREATE INDEX IF NOT EXISTS idx_ledgers_wallet ON wallet_ledgers(wallet_id, id)`,
	}
	for _, s := range steps {
		if _, err = tx.Exec(s); err != nil {
			return fmt.Errorf("迁移 wallet_ledgers 唯一约束失败: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 迁移后自检：全局唯一必须已经消失，否则这次迁移等于没做。
	still, err := ledgerHasGlobalBizNoUnique(db)
	if err != nil {
		return err
	}
	if still {
		return fmt.Errorf("迁移 wallet_ledgers 唯一约束后，全局唯一索引仍然存在")
	}
	return nil
}

// ledgerHasGlobalBizNoUnique 判断 wallet_ledgers 上是否存在「只覆盖 biz_no 一列」的唯一索引。
// 自动索引（origin='u'，来自表级 UNIQUE 约束）同样会被识别出来。
func ledgerHasGlobalBizNoUnique(db *sql.DB) (bool, error) {
	rows, err := db.Query(`SELECT il.name, il."unique", ii.name, ii.seqno
		FROM pragma_index_list('wallet_ledgers') il
		LEFT JOIN pragma_index_info(il.name) ii`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	type indexInfo struct {
		unique bool
		cols   []string
	}
	byName := map[string]*indexInfo{}
	var order []string
	for rows.Next() {
		var name string
		var isUnique, seqno int
		var col sql.NullString
		if err = rows.Scan(&name, &isUnique, &col, &seqno); err != nil {
			return false, err
		}
		it, ok := byName[name]
		if !ok {
			it = &indexInfo{unique: isUnique == 1}
			byName[name] = it
			order = append(order, name)
		}
		if col.Valid {
			it.cols = append(it.cols, col.String)
		}
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, name := range order {
		it := byName[name]
		if it.unique && len(it.cols) == 1 && it.cols[0] == "biz_no" {
			return true, nil
		}
	}
	return false, nil
}

// duplicateLedgerBizNo 返回首个「同租户内重复」的 biz_no（形如 "租户ID/单号"），没有则返回空串。
func duplicateLedgerBizNo(db *sql.DB) (string, error) {
	row := db.QueryRow(`SELECT CAST(tenant_id AS TEXT)||'/'||biz_no FROM wallet_ledgers
		GROUP BY tenant_id, biz_no HAVING COUNT(*)>1 LIMIT 1`)
	var s string
	err := row.Scan(&s)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s, nil
}

func columnExists(db *sql.DB, table, col string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt any
		if err = rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, nil
}

// seedSuperAdmin 首次部署时创建平台超管。
//
// 原实现硬编码 admin/admin123，且系统内没有任何改密入口，
// 导致该口令永久有效、任何能访问端口的人都能以超管身份登录。
// 现在改为：口令来自环境变量 ADMIN_INITIAL_PASSWORD；
// 未设置时生成一次性随机口令并打印到启动日志（只出现一次，需立即保存并修改）。
func seedSuperAdmin(db *sql.DB) error {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM users WHERE role='super'`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	pwd := strings.TrimSpace(os.Getenv("ADMIN_INITIAL_PASSWORD"))
	generated := false
	if pwd == "" {
		// 随机口令必须满足强度规则。24 位十六进制里有极小概率全是数字
		// （约 1/15 万），会被强度校验拒绝并导致启动失败 ——
		// 因此这里循环生成直到合规，而不是接受一个可能被拒的口令。
		for attempt := 0; attempt < 8; attempt++ {
			buf := make([]byte, 12)
			if _, err := rand.Read(buf); err != nil {
				return err
			}
			candidate := hex.EncodeToString(buf)
			if passwordStrengthError(candidate) == "" {
				pwd = candidate
				break
			}
		}
		if pwd == "" {
			return fmt.Errorf("生成随机初始口令失败：随机结果未通过强度校验，请重试")
		}
		generated = true
	}
	// 口令强度校验：此前这里只查长度（>= 6），弱口令可以原样成为超管口令。
	// 超管是权限最高、影响面最大的账号，必须与其它创建路径同标准。
	// 自动生成的随机口令是 24 位十六进制，含大小写字母与数字，天然满足要求。
	if msg := passwordStrengthError(pwd); msg != "" {
		return fmt.Errorf("ADMIN_INITIAL_PASSWORD 不合规：%s（留空该环境变量可自动生成随机口令）", msg)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pwd), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO users(phone,email,password_hash,name,role,status,created_at) VALUES(?,?,?,?,?,?,?)`,
		"admin", "", string(hash), "超级管理员", "super", "active", now())
	if err != nil {
		return err
	}
	if generated {
		appLog.Printf("首次部署：已创建超级管理员 admin，一次性初始口令：%s（仅显示这一次，请立即登录并修改）", pwd)
	} else {
		appLog.Printf("首次部署：已创建超级管理员 admin，初始口令来自 ADMIN_INITIAL_PASSWORD，请登录后立即修改")
	}
	return nil
}

func now() string {
	return time.Now().Format(time.RFC3339)
}