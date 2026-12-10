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

	"github.com/jshmcz/ChargingHub/internal/clock"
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
  -- self_registered：1 = 该账号是通过自助注册（手机号验证码）创建的，
  -- 用户自己证明过手机号所有权，因此租户管理员可以在后台把它挂到自己租户下。
  -- 0 = 由平台或运营创建的账号，不能被租户管理员直接拉走（否则就回到了
  -- 「用别人的手机号就能枚举并接管账号」的老问题）。
  self_registered INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_unique ON users(email) WHERE email<>'';
CREATE TABLE IF NOT EXISTS tenants (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tenant_users (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  user_id INTEGER NOT NULL REFERENCES users(id),
  role TEXT NOT NULL DEFAULT 'user',
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL,
  UNIQUE(tenant_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_tenant_users_user ON tenant_users(user_id);
CREATE TABLE IF NOT EXISTS wallets (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  tenant_user_id INTEGER NOT NULL REFERENCES tenant_users(id),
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
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  wallet_id INTEGER NOT NULL REFERENCES wallets(id),
  tenant_user_id INTEGER NOT NULL REFERENCES tenant_users(id),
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
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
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
  -- contact_phone：场站对外联系电话（用户找桩位、报障时用）。
  contact_phone TEXT NOT NULL DEFAULT '',
  -- business_hours：营业时间描述，如「00:00-24:00」「全天」。
  business_hours TEXT NOT NULL DEFAULT '',
  -- lng / lat：场站经纬度，用于「按距离排序」与地图展示。
  -- 空串表示未知坐标，排序时排在最后而不是当成 0 坐标。
  lng REAL NOT NULL DEFAULT 0,
  lat REAL NOT NULL DEFAULT 0,
  -- free_minutes：免单时长（分钟）。用户在免单时长内拔枪结束不扣费。
  free_minutes INTEGER NOT NULL DEFAULT 0,
  -- min_fee_cents：起步价（分）。订单电费低于此值时按此值收取。
  min_fee_cents INTEGER NOT NULL DEFAULT 0,
  -- max_fee_cents：封顶价（分）。单笔订单费用上限，0 表示不封顶。
  max_fee_cents INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'active',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_stations_tenant ON stations(tenant_id);
CREATE TABLE IF NOT EXISTS station_tariffs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  station_id INTEGER NOT NULL REFERENCES stations(id),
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
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  station_id INTEGER NOT NULL REFERENCES stations(id),
  device_no TEXT NOT NULL UNIQUE,
  -- device_no14 是 device_no 的后 14 位（云快充 V1.6 的桩编号为 14 位 BCD）。
  -- 早期 resolvePile 用 substr(device_no,-14)=? 做历史 16 位桩号兼容，
  -- 那是对列做函数调用 → 无法走索引 → 每次心跳都全表扫 piles。
  -- 这里把后 14 位物化成独立列并建索引，等值匹配即可命中。
  device_no14 TEXT NOT NULL DEFAULT '',
  -- status 是「设备连通状态」，只有三个取值：pending（从未接入）/ online（心跳正常）/ offline（心跳超时）。
  -- 仅由设备网关（0x01 登录、0x03 心跳）与离线巡检写入，运营侧不得手工修改。
  status TEXT NOT NULL DEFAULT 'pending',
  -- enabled 是「运营启用状态」：1=启用（可扫码、可下单），0=停用（拒绝新的充电启动）。
  -- 与设备在线状态完全解耦，停用某桩不影响它继续上报心跳。
  enabled INTEGER NOT NULL DEFAULT 1,
  notify_enabled INTEGER NOT NULL DEFAULT 1,
  last_seen_at TEXT NOT NULL DEFAULT '',
  -- firmware_version 是桩端上报的固件版本（0x01 登录帧或 0x13 扩展字段）。
  -- 现场排查「某型号桩行为异常」时，第一件事就是确认固件版本。
  firmware_version TEXT NOT NULL DEFAULT '',
  -- health 是桩健康度评分（0~100），由在线率、故障次数、离线时长综合计算。
  -- 100 = 一直在线无故障；分数越低越需要巡检。
  health INTEGER NOT NULL DEFAULT 100,
  -- fault_count 累计硬件故障上报次数（0x13 fault_code 非 0 时累加）。
  fault_count INTEGER NOT NULL DEFAULT 0,
  -- fault_note 最近一次故障描述（枪号 + 故障码），供运维列表直接展示。
  fault_note TEXT NOT NULL DEFAULT '',
  -- maintenance_status 是**人工标记**的运维状态，与 status（设备连通状态）完全解耦：
  --   normal（默认）正常运行
  --   fault 桩故障：现场或运营标记「这台桩坏了」
  --   maintenance 检修中：设备已拉到检修位
  -- 标记为故障/检修的桩会拒绝新的充电启动与新预约，
  -- 但不影响正在充电的订单，也影响它继续上报心跳。
  maintenance_status TEXT NOT NULL DEFAULT 'normal',
  -- rated_power_kw 是桩的额定功率（kW）。
  -- 用于前端展示与充电时长预估（「按 120kW 充满还需约 25 分钟」）。
  -- 0 表示未知（现场未登记），不参与任何计费计算。
  rated_power_kw REAL NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_piles_station ON piles(station_id);
CREATE INDEX IF NOT EXISTS idx_piles_tenant ON piles(tenant_id);
CREATE INDEX IF NOT EXISTS idx_piles_status ON piles(status);
CREATE TABLE IF NOT EXISTS guns (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  pile_id INTEGER NOT NULL REFERENCES piles(id),
  gun_no INTEGER NOT NULL,
  gun_code TEXT NOT NULL DEFAULT '',
  qr_token TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'idle',
  -- device_status 是桩端 0x13 上报的**原始枪状态字节**（十六进制字符串）。
  -- 平台的 status 是「业务状态」（idle/charging/fault/…），
  -- 与桩端原始状态码不是一回事：桩端状态码只有桩固件知道含义，
  -- 平台不应该猜。这里只做留痕，供现场对账与故障排查。
  device_status TEXT NOT NULL DEFAULT '',
  -- fault_code 是桩端 0x13 上报的硬件故障码（十六进制字符串），0 表示无故障。
  fault_code TEXT NOT NULL DEFAULT '',
  -- last_report_at 是最近一次收到该枪 0x13 上报的时间。
  last_report_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  UNIQUE(pile_id, gun_no),
  UNIQUE(gun_code),
  UNIQUE(qr_token)
);
CREATE INDEX IF NOT EXISTS idx_guns_pile ON guns(pile_id);
CREATE INDEX IF NOT EXISTS idx_guns_tenant ON guns(tenant_id);
CREATE INDEX IF NOT EXISTS idx_guns_status ON guns(status);
CREATE TABLE IF NOT EXISTS reservations (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  station_id INTEGER NOT NULL REFERENCES stations(id),
  gun_id INTEGER NOT NULL REFERENCES guns(id),
  tenant_user_id INTEGER NOT NULL REFERENCES tenant_users(id),
  start_at TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending',
  created_at TEXT NOT NULL,
  started_at TEXT NOT NULL DEFAULT '',
  closed_at TEXT NOT NULL DEFAULT '',
  postpone_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_res_pending ON reservations(status, start_at);
CREATE INDEX IF NOT EXISTS idx_res_gun ON reservations(gun_id);
CREATE INDEX IF NOT EXISTS idx_res_tenant_user ON reservations(tenant_user_id);
CREATE TABLE IF NOT EXISTS orders (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL REFERENCES tenants(id),
  station_id INTEGER NOT NULL REFERENCES stations(id),
  gun_id INTEGER NOT NULL REFERENCES guns(id),
  tenant_user_id INTEGER NOT NULL REFERENCES tenant_users(id),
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
  -- pile_amount_cents：桩端 0x3B 上报的**桩端计费金额**（分）。
  -- 平台按分时费率算出的 amount_cents 与它不一致时，就是「桩屏金额与平台账单对不上」，
  -- 早期只写日志，容器重启即丢失，现场无从对账。这里落库以便比对。
  pile_amount_cents INTEGER NOT NULL DEFAULT 0,
  -- stop_reason：桩端上报的停止原因码（十六进制字符串），0 表示正常结束。
  stop_reason TEXT NOT NULL DEFAULT '',
  -- gun_fault_code：本单充电期间桩端上报过的硬件故障码。
  gun_fault_code TEXT NOT NULL DEFAULT '',
  last_report_at TEXT NOT NULL DEFAULT '',
  -- realtime_paid_cents：本单已经通过「实时扣减」从钱包扣走的金额（分）。
  -- 充电过程中钱包余额随电量实时下降，这里记录累计已扣额；
  -- 结算时只补扣「最终账单 - 已扣额」的差额，避免二次扣款。
  realtime_paid_cents INTEGER NOT NULL DEFAULT 0,
  -- live_amount_cents：充电过程中按当前电量算出的实时预估账单（分）。
  -- 用户端「充电中已花费多少」读这个字段；结算后与 amount_cents 相等。
  live_amount_cents INTEGER NOT NULL DEFAULT 0,
  -- realtime_seq：实时扣费流水序号，用来生成幂等单号 RT:<订单号>:<序号>。
  realtime_seq INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_orders_status ON orders(status, end_at);
CREATE INDEX IF NOT EXISTS idx_orders_gun ON orders(gun_id);
CREATE INDEX IF NOT EXISTS idx_orders_tenant ON orders(tenant_id);
CREATE INDEX IF NOT EXISTS idx_orders_tenant_user ON orders(tenant_id, tenant_user_id);
CREATE TABLE IF NOT EXISTS energy_snapshots (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  order_id INTEGER NOT NULL REFERENCES orders(id),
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
CREATE INDEX IF NOT EXISTS idx_sessions_expiry ON sessions(expires_at);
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
  order_id INTEGER NOT NULL REFERENCES orders(id),
  device_no TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  reported_wh INTEGER NOT NULL DEFAULT 0,
  booked_wh INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_anomaly_order ON order_anomalies(order_id, id);
-- 注意：防重复刷表的唯一索引 idx_anomaly_dedup 由 v7 迁移创建，
-- 不放在这里 —— 存量库可能已有重复行，若在建表阶段就加唯一索引，
-- OpenDB 会在迁移执行前直接失败，连清理重复行的机会都没有。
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
-- audit_logs 审计日志：登录/改价/租户管理/凭据变更等关键事件入库。
--
-- 早期审计只写 stdout，容器日志轮转上限 30MB 且随容器销毁而消失，
-- 「三个月前谁把费率从 1.2 改成 3.5」这类问题永远查不到。
-- 这张表只增不改：接口层不提供任何修改/删除入口。
CREATE TABLE IF NOT EXISTS audit_logs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL DEFAULT 0,
  operator_id INTEGER NOT NULL DEFAULT 0,
  operator_role TEXT NOT NULL DEFAULT '',
  action TEXT NOT NULL,
  target TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  ua TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_tenant ON audit_logs(tenant_id, id);
CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_logs(action, id);
-- alerts 告警中心：桩离线、结算失败、通知失败、命令超时等运营事件。
-- 早期这些事件只出现在 stdout，运营没有任何感知渠道。
CREATE TABLE IF NOT EXISTS alerts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL DEFAULT 0,
  level TEXT NOT NULL DEFAULT 'info',
  category TEXT NOT NULL DEFAULT '',
  title TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  device_no TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'open',
  created_at TEXT NOT NULL,
  acked_at TEXT NOT NULL DEFAULT '',
  acked_by INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_alerts_tenant ON alerts(tenant_id, id);
CREATE INDEX IF NOT EXISTS idx_alerts_status ON alerts(status, id);
-- messages 站内信：给充电用户的系统消息（余额预警、异常提醒）。
-- 与 notifications（发往邮箱的通知记录）分开：站内信是「站内」的，
-- 不依赖 SMTP 是否配置成功。
CREATE TABLE IF NOT EXISTS messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tenant_id INTEGER NOT NULL DEFAULT 0,
  user_id INTEGER NOT NULL REFERENCES users(id),
  title TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  read_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_user ON messages(user_id, id);
-- verification_codes 注册与找回密码的短信验证码。
-- 只保存哈希（SHA-256），不保存明文：数据库被拖走时不能直接拿来用。
CREATE TABLE IF NOT EXISTS verification_codes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  phone TEXT NOT NULL,
  code_hash TEXT NOT NULL,
  purpose TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  expires_at TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_vcode_phone ON verification_codes(phone, purpose);
`

// schemaVersion 当前数据库结构版本号。
//
// 早期迁移完全靠「CREATE TABLE IF NOT EXISTS + ALTER TABLE ADD COLUMN」的
// 幂等写法，没有版本号，也没有顺序保证：
//   - 无法判断某个迁移是否已执行过（只能靠「列是否存在」这种间接推断）；
//   - 无法执行「降序不可逆」的迁移（例如重建表改唯一约束）；
//   - 多一步迁移出错时，只能靠肉眼看 SQL 判断跑到哪一步了。
//
// 引入 PRAGMA user_version 作为结构版本：
// 每个迁移带一个版本号，迁移框架按版本号升序执行、只执行比当前版本新的。
// user_version 是 SQLite 内置的整数头，存的是「文件格式版本」，
// 但它就是干这个用的 —— 社区普遍这么用，且不额外占空间。
const schemaVersion = 7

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
	// 版本化迁移框架：按版本号升序执行，只跑比库内版本新的那些。
	cur, err := dbVersion(db)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("read schema version: %w", err)
	}
	for _, m := range migrations {
		if m.version <= cur {
			continue
		}
		if err = m.apply(db); err != nil {
			db.Close()
			return nil, fmt.Errorf("migration v%d (%s): %w", m.version, m.name, err)
		}
		if err = setDBVersion(db, m.version); err != nil {
			db.Close()
			return nil, fmt.Errorf("set schema version %d: %w", m.version, err)
		}
		appLog.Printf("migrate: applied v%d (%s)", m.version, m.name)
	}
	// 兜底：即便版本号已是最新，也确保所有迁移的最终效果存在
	// （旧库可能是手工改过 user_version 的极端情况）。
	if err = ensureSchema(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("ensure schema: %w", err)
	}
	if err = seedSuperAdmin(db, cfg); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// migration 一条版本化迁移。
type migration struct {
	version int
	name    string
	apply   func(*sql.DB) error
}

// migrations 全部版本化迁移，按 version 升序。
//
// v1/v2 是历史迁移（原本以独立函数形式存在），在版本框架引入前
// 已经以幂等方式在每次启动时执行过，所以它们的 apply 依然是幂等的，
// 只是被纳入了版本管理。
// v3 起是本次新增的结构变更。
var migrations = []migration{
	{version: 1, name: "columns", apply: migrateColumns},
	{version: 2, name: "user_email_unique", apply: migrateUserEmailUnique},
	{version: 3, name: "indexes", apply: migrateIndexes},
	{version: 4, name: "timestamps_to_utc", apply: migrateTimestampsToUTC},
	{version: 5, name: "foreign_keys", apply: migrateForeignKeys},
	{version: 6, name: "realtime_charge", apply: migrateRealtimeCharge},
	{version: 7, name: "anomaly_dedup", apply: migrateAnomalyDedup},
}

// dbVersion 读取当前结构版本号。
func dbVersion(db *sql.DB) (int, error) {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

// setDBVersion 写入结构版本号。
func setDBVersion(db *sql.DB, v int) error {
	_, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, v))
	return err
}

// ensureSchema 幂等地保证关键索引与表存在。
//
// 之所以要在版本框架之外再做一次「兜底」：版本号可能被外部工具
// （或一次手工改库的运维操作）改乱，导致某个迁移被跳过。
// 这里保证「无论版本号如何，索引都在」。
//
// 必须**先补列再建索引**：索引依赖的列（piles.device_no14 等）
// 是迁移里新增的，若版本号被改乱导致 migrateColumns 被跳过，
// 直接建索引会报「no such column」。
func ensureSchema(db *sql.DB) error {
	if err := migrateColumns(db); err != nil {
		return err
	}
	return migrateIndexes(db)
}

// migrateIndexes 补齐查询用到的索引。
//
// 早期建表只给一部分表建了索引，11 处高频查询缺索引：
// piles.tenant_id / guns.tenant_id / orders.gun_id / orders.tenant_id /
// reservations.gun_id / users.email / piles.status / guns.status ...
// 这些列全都出现在「按租户/按枪/按状态」的过滤条件里，
// 站点跑上几个月后单次列表查询就会退化成全表扫。
func migrateIndexes(db *sql.DB) error {
	stmts := []string{
		`CREATE INDEX IF NOT EXISTS idx_piles_tenant ON piles(tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_piles_status ON piles(status)`,
		`CREATE INDEX IF NOT EXISTS idx_guns_tenant ON guns(tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_guns_status ON guns(status)`,
		`CREATE INDEX IF NOT EXISTS idx_res_gun ON reservations(gun_id)`,
		`CREATE INDEX IF NOT EXISTS idx_res_tenant_user ON reservations(tenant_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_orders_gun ON orders(gun_id)`,
		`CREATE INDEX IF NOT EXISTS idx_orders_tenant ON orders(tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_orders_tenant_user ON orders(tenant_id, tenant_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expiry ON sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_users_email ON users(email)`,
		`CREATE INDEX IF NOT EXISTS idx_wallets_tenant_user ON wallets(tenant_id, tenant_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ledgers_tenant_user ON wallet_ledgers(tenant_id, tenant_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ledgers_tenant_created ON wallet_ledgers(tenant_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_tariffs_station ON station_tariffs(station_id, id)`,
		// 桩号尾部匹配索引：resolvePile 早期用 `substr(device_no,-14)=?`
		// 做兼容匹配，那是对列做函数调用 → 索引失效 → 每帧心跳都全表扫 piles。
		// 改为把「后 14 位」物化成 device_no14 列并建索引，查询走索引等值匹配。
		`CREATE INDEX IF NOT EXISTS idx_piles_dev14 ON piles(device_no14)`,
		// 场站坐标：按距离排序 / 地图筛选
		`CREATE INDEX IF NOT EXISTS idx_stations_geo ON stations(tenant_id, lng, lat)`,
		// 告警去重：同 (category, device_no) 30 分钟窗口内不重复
		`CREATE INDEX IF NOT EXISTS idx_alerts_dedupe ON alerts(category, device_no, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_alerts_tenant ON alerts(tenant_id, status, id)`,
		// 站内信：按用户取未读
		`CREATE INDEX IF NOT EXISTS idx_messages_user ON messages(tenant_id, user_id, read_at, id)`,
		// 审计日志：按租户 + 时间倒序查询
		`CREATE INDEX IF NOT EXISTS idx_audit_tenant ON audit_logs(tenant_id, id)`,
		// 验证码：按手机号 + 类型取最新
		`CREATE INDEX IF NOT EXISTS idx_vcode_phone ON verification_codes(phone, purpose, id)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	// device_no14 物化列：用触发器自动维护，避免每条 INSERT 都要记得填。
	if err := migratePileDeviceNo14(db); err != nil {
		return err
	}
	return nil
}

// migratePileDeviceNo14 维护 piles.device_no14（device_no 的后 14 位）。
//
// 背景：设备网关的 resolvePile 早期写成
//
//	WHERE device_no=? OR substr(device_no,-14)=?
//
// substr() 是对列做函数调用 → SQLite 无法使用索引 → 每来一帧心跳
// （桩端 10 秒一次）就全表扫一遍 piles。桩数量上百后，
// 网关的 DB 写入会把唯一的 SQLite 连接占满，API 全面卡顿。
//
// 修法：把后 14 位物化成独立列 + 索引，等值匹配即可命中。
// 用触发器维护，任何写入路径（管理端、批量导入、测试）都自动生效。
func migratePileDeviceNo14(db *sql.DB) error {
	// 回填历史数据（幂等）。
	if _, err := db.Exec(`UPDATE piles SET device_no14=substr(device_no,-14)
		WHERE device_no<>'' AND device_no14<>substr(device_no,-14)`); err != nil {
		return fmt.Errorf("backfill device_no14: %w", err)
	}
	// 触发器：INSERT 时写入，UPDATE device_no 时同步。
	// CREATE TRIGGER IF NOT EXISTS 保证重复执行安全。
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS trg_piles_dev14_ins
		AFTER INSERT ON piles
		BEGIN
			UPDATE piles SET device_no14=substr(NEW.device_no,-14)
			WHERE id=NEW.id AND device_no14<>substr(NEW.device_no,-14);
		END`); err != nil {
		return fmt.Errorf("create trigger piles dev14 ins: %w", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER IF NOT EXISTS trg_piles_dev14_upd
		AFTER UPDATE OF device_no ON piles
		BEGIN
			UPDATE piles SET device_no14=substr(NEW.device_no,-14)
			WHERE id=NEW.id AND device_no14<>substr(NEW.device_no,-14);
		END`); err != nil {
		return fmt.Errorf("create trigger piles dev14 upd: %w", err)
	}
	return nil
}

// migrateTimestampsToUTC 把历史时间戳统一成 UTC（`...Z`）格式。
//
// 为什么必须做数据迁移（不能只改写入代码）：
// 时间比较在 SQLite 里是**字符串字典序比较**。
// 旧数据形如 `2026-12-09T11:37:08+08:00`，新数据形如 `2026-12-09T03:37:08Z`：
//
//	"2026-12-09T11:37:08+08:00" > "2026-12-09T03:37:08Z"   ← 字典序
//	但实际时间点前者比后者晚 8 小时                        ← 真实时间
//
// 两串混存后，「今天的订单」「近 7 天的流水」「会话是否过期」
// 全部算错 —— 而且不报错，只是数字 quietly 地不对。
//
// 迁移方式：用 SQLite 的 strftime('%Y-%m-%dT%H:%M:%SZ', col) 转换。
// SQLite 的日期函数能解析 RFC3331 带偏移的输入并统一转成 UTC，
// 正是我们要的语义。
//
// 幂等：已经带 Z 的值再转一次结果不变，所以重复执行安全。
func migrateTimestampsToUTC(db *sql.DB) error {
	// 需要转换的 (表, 列) 清单。
	// 只列**存放绝对时刻**的列；像 stations.default_start_time（"22:00"）
	// 这种时刻字符串绝不能碰。
	targets := []struct{ table, col string }{
		{"users", "created_at"},
		{"tenants", "created_at"},
		{"tenant_users", "created_at"},
		{"stations", "created_at"},
		{"station_tariffs", "created_at"},
		{"piles", "created_at"},
		{"piles", "last_seen_at"},
		{"guns", "created_at"},
		{"guns", "last_report_at"},
		{"reservations", "start_at"},
		{"reservations", "created_at"},
		{"reservations", "started_at"},
		{"reservations", "closed_at"},
		{"orders", "start_at"},
		{"orders", "end_at"},
		{"orders", "settle_at"},
		{"orders", "settle_retry_at"},
		{"orders", "last_report_at"},
		{"orders", "created_at"},
		{"energy_snapshots", "at"},
		{"sessions", "created_at"},
		{"sessions", "last_active"},
		{"sessions", "expires_at"},
		{"wallet_ledgers", "created_at"},
		{"wallets", "updated_at"},
		{"device_commands", "created_at"},
		{"device_commands", "acked_at"},
		{"device_commands", "expires_at"},
		{"notifications", "created_at"},
		{"notifications", "sent_at"},
		{"order_anomalies", "created_at"},
		{"platform_configs", "updated_at"},
		{"login_attempts", "first_fail_at"},
		{"login_attempts", "last_fail_at"},
		{"login_attempts", "locked_until"},
		{"login_attempts", "updated_at"},
		{"audit_logs", "created_at"},
		{"alerts", "created_at"},
		{"messages", "created_at"},
		{"messages", "read_at"},
		{"verification_codes", "created_at"},
		{"verification_codes", "expires_at"},
	}
	for _, t := range targets {
		// 表或列不存在时跳过（旧库可能根本没有这张表）。
		has, err := columnExists(db, t.table, t.col)
		if err != nil {
			return err
		}
		if !has {
			continue
		}
		// 只转换「能解析成时间」且「还不是 UTC 格式」的值。
		// strftime 对无法解析的输入返回 NULL，所以用 IS NOT NULL 过滤，
		// 避免把非法值写成 NULL。
		stmt := fmt.Sprintf(`UPDATE %s SET %s=strftime('%%Y-%%m-%%dT%%H:%%M:%%SZ', %s)
			WHERE %s<>'' AND %s IS NOT NULL
			  AND strftime('%%Y-%%m-%%dT%%H:%%M:%%SZ', %s)<>%s`,
			t.table, t.col, t.col, t.col, t.col, t.col, t.col)
		if _, err = db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate timestamps %s.%s: %w", t.table, t.col, err)
		}
	}
	return nil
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
		// 自助注册标记：用户自己验证过手机号所有权的账号才允许被租户拉走。
		{"users", "self_registered", "INTEGER NOT NULL DEFAULT 0"},
		// 枪端设备上报状态（0x13）：留痕桩端原始状态与故障码
		{"guns", "device_status", "TEXT NOT NULL DEFAULT ''"},
		{"guns", "fault_code", "TEXT NOT NULL DEFAULT ''"},
		{"guns", "last_report_at", "TEXT NOT NULL DEFAULT ''"},
		// 桩健康度与固件版本
		{"piles", "firmware_version", "TEXT NOT NULL DEFAULT ''"},
		{"piles", "health", "INTEGER NOT NULL DEFAULT 100"},
		{"piles", "fault_count", "INTEGER NOT NULL DEFAULT 0"},
		{"piles", "fault_note", "TEXT NOT NULL DEFAULT ''"},
		// 桩端上报金额 / 停止原因 / 故障码（用于与平台账单对账）
		{"orders", "pile_amount_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "stop_reason", "TEXT NOT NULL DEFAULT ''"},
		{"orders", "gun_fault_code", "TEXT NOT NULL DEFAULT ''"},
		// 场站联系方式 / 营业时间 / 坐标（地图距离排序）
		{"stations", "contact_phone", "TEXT NOT NULL DEFAULT ''"},
		{"stations", "business_hours", "TEXT NOT NULL DEFAULT ''"},
		{"stations", "lng", "REAL NOT NULL DEFAULT 0"},
		{"stations", "lat", "REAL NOT NULL DEFAULT 0"},
		// 免单时长 / 起步价 / 封顶价
		{"stations", "free_minutes", "INTEGER NOT NULL DEFAULT 0"},
		{"stations", "min_fee_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"stations", "max_fee_cents", "INTEGER NOT NULL DEFAULT 0"},
		// 桩号尾 14 位物化列（resolvePile 走索引用）
		{"piles", "device_no14", "TEXT NOT NULL DEFAULT ''"},
		// 人工标记的运维状态（正常/故障/检修中）+ 额定功率
		{"piles", "maintenance_status", "TEXT NOT NULL DEFAULT 'normal'"},
		{"piles", "rated_power_kw", "REAL NOT NULL DEFAULT 0"},
		// 实时扣减：充电过程中钱包实时扣款，用户端实时看到已花费金额。
		{"orders", "realtime_paid_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "live_amount_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"orders", "realtime_seq", "INTEGER NOT NULL DEFAULT 0"},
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
		clock.Format2(clock.Now().Add(time.Hour)))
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

// migrateRealtimeCharge 补齐「实时扣减」所需的三个列。
//
// 为什么单独一个版本：这三个列是充电实时扣费与用户端实时金额展示的地基，
// 缺任何一列都会让实时扣费路径直接报错（而不是退化成旧行为），
// 因此升级必须显式、可追溯，而不是靠 ensureSchema 顺手补上。
//
// 幂等：列已存在就跳过，重复执行无副作用。
func migrateRealtimeCharge(db *sql.DB) error {
	cols := []struct{ col, def string }{
		{"realtime_paid_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"live_amount_cents", "INTEGER NOT NULL DEFAULT 0"},
		{"realtime_seq", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, c := range cols {
		exists, err := columnExists(db, "orders", c.col)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err = db.Exec(fmt.Sprintf("ALTER TABLE orders ADD COLUMN %s %s", c.col, c.def)); err != nil {
			return err
		}
	}
	return nil
}

// migrateAnomalyDedup 给 order_anomalies 加防重复索引。
//
// 桩端重传同一笔「平台账面与桩端账单不一致」时，每次都会 INSERT 一条
// 完全相同的记录；网络不稳时一笔差异能刷出几十条，运营看到的异常数
// 完全失真，也没法判断到底是 1 次对账问题还是 100 次。
// 先按业务键去重（保留最早一条的现场时间），再建唯一索引从根上防刷表。
//
// 幂等：重复执行时 DELETE 影响 0 行，CREATE UNIQUE INDEX IF NOT EXISTS 跳过。
func migrateAnomalyDedup(db *sql.DB) error {
	has, err := columnExists(db, "order_anomalies", "id")
	if err != nil {
		return err
	}
	if !has {
		return nil // 极老库没有这张表，跳过。
	}
	if _, err = db.Exec(`DELETE FROM order_anomalies WHERE id NOT IN (
		SELECT MIN(id) FROM order_anomalies
		GROUP BY order_id, device_no, reason, reported_wh, booked_wh)`); err != nil {
		return err
	}
	_, err = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_anomaly_dedup
		ON order_anomalies(order_id, device_no, reason, reported_wh, booked_wh)`)
	return err
}

// migrateUserEmailUnique 给 users.email 建唯一索引（部分唯一：只约束非空邮箱）。
//
// 为什么需要：
//
//  1. users.email 原本没有任何唯一约束，同一个邮箱可以被多个账号占用。
//  2. 登录查询是 `WHERE phone=? OR email=?`，命中哪一行取决于 SQLite 的执行计划，
//     邮箱重复时可能登录到**别人**的账号上 —— 这是直接的越权。
//
// 为什么用部分唯一索引（WHERE email <> ”）：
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
		// 这里**故意不加 REFERENCES**：旧库里 wallet_ledgers 常常引用
		// 已不存在的 wallets / tenant_users（历史孤儿行），带着外键重建
		// 会让 INSERT ... SELECT 直接失败，服务起不来。
		// 外键由 v5 (migrateForeignKeys) 负责：它会先做孤儿自检，
		// 数据干净才加约束，有孤儿就跳过并告警。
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
// 未设置时生成一次性随机口令，写入**权限 0600 的文件**。
//
// 为什么写文件而不是打印到 stdout（P2「初始口令进 stdout」）：
// 容器日志会被 docker logs / journald / 日志采集系统收走，
// 往往长期留存在第三方系统里，等于把超管口令散播到平台之外。
// 打印到 stdout 的那一刻，口令就已经离开了这台机器的安全边界。
// 写文件 + 0600 权限把口令留在本地文件系统里，
// 运维用 docker exec cat 一次即可，事后立刻删掉。
//
// 若连文件也写不了（目录只读），退回打印，但会明确警告。
func seedSuperAdmin(db *sql.DB, cfg config.Config) error {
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
	if !generated {
		appLog.Printf("首次部署：已创建超级管理员 admin，初始口令来自 ADMIN_INITIAL_PASSWORD，请登录后立即修改")
		return nil
	}
	// 随机口令：写入 0600 权限的文件，不进 stdout。
	if path, werr := writeInitialPasswordFile(cfg.DBPath, pwd); werr == nil {
		appLog.Printf("首次部署：已创建超级管理员 admin，一次性初始口令已写入 %s"+
			"（权限 0600，仅显示这一次；请立即登录修改并删除该文件）", path)
	} else {
		// 写不了文件只能退回打印，但要明确警告这是妥协方案。
		appLog.Printf("警告：初始口令文件写入失败（%v）。"+
			"一次性初始口令：%s（仅显示这一次，请立即登录并修改）", werr, pwd)
	}
	return nil
}

// writeInitialPasswordFile 把一次性初始口令写入数据库同目录下的
// initial-admin-password.txt，权限 0600。
//
// 放在数据库同目录是因为运维一定知道这个路径（DB_PATH），
// 不需要额外记「口令文件在哪」。写完不自动删除 ——
// 自动删除会让运维还没来得及 cat 就丢出口令，只能重新生成。
func writeInitialPasswordFile(dbPath, pwd string) (string, error) {
	dir := filepath.Dir(dbPath)
	if dir == "." || dir == "" {
		dir = "."
	}
	path := filepath.Join(dir, "initial-admin-password.txt")
	content := fmt.Sprintf("ChargingHub 平台超管初始口令（一次性，请立即登录修改并删除本文件）\n"+
		"用户名：admin\n口令：%s\n生成时间：%s\n", pwd, now())
	// 先写临时文件再改名，避免进程中断留下半截文件。
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	// Rename 保留原文件权限，但保险起见再显式设置一次。
	_ = os.Chmod(path, 0o600)
	return path, nil
}

// now 返回当前时刻的落库字符串。
//
// 统一走 internal/clock：UTC + 固定 `Z` 格式。
// 早期这里用 time.Now().Format(time.RFC3339)，会把运行环境的本地时区
// 烧进数据 —— 同一份代码在 CST 开发机与 UTC 容器里写出的字符串不同，
// 而 SQLite 的时间比较是字典序比较，偏移不一致时比较结果就是错的。
// 详见 internal/clock 的包注释。
func now() string {
	return clock.NowString()
}
