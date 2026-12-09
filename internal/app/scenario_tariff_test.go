package app

import (
	"encoding/json"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// 本文件覆盖「计费口径」类缺陷：费率快照、TOU 取整、时段对齐、邮箱唯一性。
//
// 这些缺陷的共同特征是「账算得出，但算错」——
// 不会触发任何报错，只会让用户被少收钱、被多收钱、或登进别人的账号。
// 常规的接口级测试很难发现，必须显式断言「算出来的钱对不对」。

// TestScenarioTariffSnapshotFreezesPriceAtOrderStart 场景：
// 用户按下单价 100 分/度启动充电，充电期间运营把场站电价改成 200 分/度，
// 订单结算时必须仍按 100 分/度计费。
//
// 修复前：结算时才从 stations 读当前价 → 这笔已充完的订单被按 200 分/度结算，
// 用户被多收一倍钱，是最容易引发投诉与退款纠纷的一类问题。
func TestScenarioTariffSnapshotFreezesPriceAtOrderStart(t *testing.T) {
	e := newScenarioEnv(t)
	e.seedBalance(100000)

	// 启动前电价 100 分/度
	if _, err := e.db.Exec(`UPDATE stations SET price_cents_per_kwh=100, service_fee_cents_per_kwh=20 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	code, resp := e.startCharge(e.gunID)
	if code != 200 {
		t.Fatalf("start charge failed: %d %v", code, resp)
	}
	orderID := e.lastOrderID()

	// 充电期间运营改价：单价翻倍
	if _, err := e.db.Exec(`UPDATE stations SET price_cents_per_kwh=200 WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	// 桩端上报终值 10000Wh，触发结算
	if _, err := e.db.Exec(`UPDATE orders SET energy_wh=10000, energy_final=1, end_at=? WHERE id=?`,
		time.Now().Format(time.RFC3339), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle failed: %v", err)
	}

	// 期望：按启动时的 100 分/度 × 10000Wh = 1000 分电费 + 20×10=200 分服务费
	var energyFee, serviceFee, amount int64
	if err := e.db.QueryRow(`SELECT energy_fee_cents,service_fee_cents,amount_cents FROM orders WHERE id=?`, orderID).
		Scan(&energyFee, &serviceFee, &amount); err != nil {
		t.Fatal(err)
	}
	if energyFee != 1000 || serviceFee != 200 || amount != 1200 {
		t.Fatalf("tariff snapshot not applied: energy=%d service=%d amount=%d, want 1000/200/1200",
			energyFee, serviceFee, amount)
	}
	e.assertAllInvariants("费率快照")
}

// TestScenarioTariffSnapshotFreezesTouPeriods 场景：
// 分时场站在充电期间调整了尖峰平谷的时段划分与价格，
// 已开始的订单必须仍按启动时的时段表计费。
//
// 修复前：结算时从 station_tariffs 读当前时段表 → 运营改时段后，
// 已经开始的订单按新时段重新划分，账单与用户充电时的预期完全不同。
func TestScenarioTariffSnapshotFreezesTouPeriods(t *testing.T) {
	e := newScenarioEnv(t)
	e.seedBalance(100000)

	// 切到分时模式：峰段 00:00-24:00 全天，电价 100、服务费 20
	if _, err := e.db.Exec(`UPDATE stations SET tariff_mode='tou', price_cents_per_kwh=100,
		service_fee_cents_per_kwh=20 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`DELETE FROM station_tariffs WHERE station_id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,
		price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
		VALUES(1,'平','00:00','24:00',100,20,1,'2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	code, resp := e.startCharge(e.gunID)
	if code != 200 {
		t.Fatalf("start charge failed: %d %v", code, resp)
	}
	orderID := e.lastOrderID()

	// 充电期间运营把电价翻倍并改了时段名
	if _, err := e.db.Exec(`UPDATE stations SET price_cents_per_kwh=200 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE station_tariffs SET price_cents_per_kwh=200, period_name='峰' WHERE station_id=1`); err != nil {
		t.Fatal(err)
	}

	if _, err := e.db.Exec(`UPDATE orders SET energy_wh=10000, energy_final=1, end_at=? WHERE id=?`,
		time.Now().Format(time.RFC3339), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle failed: %v", err)
	}

	var energyFee, serviceFee int64
	if err := e.db.QueryRow(`SELECT energy_fee_cents,service_fee_cents FROM orders WHERE id=?`, orderID).
		Scan(&energyFee, &serviceFee); err != nil {
		t.Fatal(err)
	}
	// 期望仍按 100/20 计费：10000Wh → 1000 电费 + 200 服务费
	if energyFee != 1000 || serviceFee != 200 {
		t.Fatalf("tou snapshot not applied: energy=%d service=%d, want 1000/200", energyFee, serviceFee)
	}
	e.assertAllInvariants("分时快照")
}

// TestScenarioLegacyOrderWithoutSnapshotFallsBack 场景：
// 老订单（升级前建立，没有费率快照）结算时回退到场站当前费率，
// 不能因为没有快照就结算失败或按 0 元计费。
func TestScenarioLegacyOrderWithoutSnapshotFallsBack(t *testing.T) {
	e := newScenarioEnv(t)
	e.seedBalance(100000)
	if _, err := e.db.Exec(`UPDATE stations SET price_cents_per_kwh=100, service_fee_cents_per_kwh=20 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	// 直接插入一笔没有快照的订单（模拟升级前的存量数据）
	if _, err := e.db.Exec(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,
		start_at,end_at,energy_wh,energy_final,tariff_snapshot,created_at)
		VALUES(9001,1,1,1,1,'pending_settle',?,?,10000,1,'',?)`,
		time.Now().Format(time.RFC3339), time.Now().Format(time.RFC3339), time.Now().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(9001); err != nil {
		t.Fatalf("legacy order settle failed: %v", err)
	}
	var amount int64
	if err := e.db.QueryRow(`SELECT amount_cents FROM orders WHERE id=9001`).Scan(&amount); err != nil {
		t.Fatal(err)
	}
	if amount != 1200 {
		t.Fatalf("legacy fallback wrong: amount=%d want 1200", amount)
	}
	e.assertAllInvariants("老订单回退")
}

// TestScenarioTouRoundingDoesNotLoseCents 场景：
// 48 段（协议 0x0A 的半小时段数）分时计费，总额必须等于「总电量×单价/1000」。
//
// 修复前每段各自整除，48 段累计少收约 41 分/单 —— 用户被系统性少收钱。
func TestScenarioTouRoundingDoesNotLoseCents(t *testing.T) {
	e := newScenarioEnv(t)
	e.seedBalance(100000)
	if _, err := e.db.Exec(`UPDATE stations SET tariff_mode='tou', price_cents_per_kwh=133,
		service_fee_cents_per_kwh=67 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`DELETE FROM station_tariffs WHERE station_id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,
		price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
		VALUES(1,'谷','00:00','24:00',133,67,1,'2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	code, resp := e.startCharge(e.gunID)
	if code != 200 {
		t.Fatalf("start charge failed: %d %v", code, resp)
	}
	orderID := e.lastOrderID()

	// 48 段快照，每段 999Wh
	base := time.Now().Add(-24 * time.Hour)
	cum := int64(0)
	for i := 0; i < 48; i++ {
		cum += 999
		at := base.Add(time.Duration(i) * 30 * time.Minute).Format(time.RFC3339)
		if _, err := e.db.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(?,?,?)`,
			orderID, at, cum); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Exec(`UPDATE orders SET energy_wh=?, energy_final=1, end_at=? WHERE id=?`,
		cum, time.Now().Format(time.RFC3339), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle failed: %v", err)
	}

	var energyFee, serviceFee int64
	if err := e.db.QueryRow(`SELECT energy_fee_cents,service_fee_cents FROM orders WHERE id=?`, orderID).
		Scan(&energyFee, &serviceFee); err != nil {
		t.Fatal(err)
	}
	wantEnergy := cum * 133 / 1000
	wantService := cum * 67 / 1000
	if energyFee != wantEnergy || serviceFee != wantService {
		t.Fatalf("tou rounding loss: got %d/%d want %d/%d",
			energyFee, serviceFee, wantEnergy, wantService)
	}
	e.assertAllInvariants("分时取整")
}

// TestScenarioTouSegmentsSumToTotal 场景：
// 账单明细里各段的金额之和必须等于总额 —— 用户看账单时不能发现明细与合计对不上。
func TestScenarioTouSegmentsSumToTotal(t *testing.T) {
	e := newScenarioEnv(t)
	e.seedBalance(100000)
	if _, err := e.db.Exec(`UPDATE stations SET tariff_mode='tou', price_cents_per_kwh=133,
		service_fee_cents_per_kwh=67 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`DELETE FROM station_tariffs WHERE station_id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,
		price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
		VALUES(1,'谷','00:00','24:00',133,67,1,'2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	code, resp := e.startCharge(e.gunID)
	if code != 200 {
		t.Fatalf("start charge failed: %d %v", code, resp)
	}
	orderID := e.lastOrderID()

	base := time.Now().Add(-24 * time.Hour)
	cum := int64(0)
	for i := 0; i < 48; i++ {
		cum += 999
		at := base.Add(time.Duration(i) * 30 * time.Minute).Format(time.RFC3339)
		if _, err := e.db.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(?,?,?)`,
			orderID, at, cum); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.db.Exec(`UPDATE orders SET energy_wh=?, energy_final=1, end_at=? WHERE id=?`,
		cum, time.Now().Format(time.RFC3339), orderID); err != nil {
		t.Fatal(err)
	}
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatalf("settle failed: %v", err)
	}

	var detail string
	var totalEnergy, totalService int64
	if err := e.db.QueryRow(`SELECT tariff_detail,energy_fee_cents,service_fee_cents FROM orders WHERE id=?`, orderID).
		Scan(&detail, &totalEnergy, &totalService); err != nil {
		t.Fatal(err)
	}
	bd, ok := decodeBreakdown(detail)
	if !ok {
		t.Fatalf("cannot decode tariff detail: %s", detail)
	}
	var segEnergy, segService int64
	for _, s := range bd.Segments {
		segEnergy += s.EnergyFee
		segService += s.ServiceFee
	}
	if segEnergy != totalEnergy || segService != totalService {
		t.Fatalf("segment sum != total: segments %d/%d vs total %d/%d",
			segEnergy, segService, totalEnergy, totalService)
	}
}

// TestScenarioPeriodBoundaryMustAlignHalfHour 场景：
// 配置 08:15-12:15 这类不对齐半小时的时段必须被拒绝。
//
// 协议 0x0A 只有 48 个半小时段，桩屏按 :00/:30 切换；
// 平台按分钟匹配会出现「同一段时间两边显示不同电价」的钱款争议。
func TestScenarioPeriodBoundaryMustAlignHalfHour(t *testing.T) {
	// 开始时间不对齐
	err := validatePeriods([]tariffPeriodReq{
		{Name: "谷", Start: "00:00", End: "08:15", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
		{Name: "峰", Start: "08:15", End: "24:00", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 1},
	})
	if err == nil {
		t.Fatalf("unaligned period boundary should be rejected")
	}
	// 结束时间不对齐
	err = validatePeriods([]tariffPeriodReq{
		{Name: "谷", Start: "00:00", End: "08:45", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
		{Name: "峰", Start: "08:00", End: "24:00", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 1},
	})
	if err == nil {
		t.Fatalf("unaligned period end should be rejected")
	}
	// 对齐的写法必须放行（含 XX:59 结束这种等价写法）
	if err = validatePeriods([]tariffPeriodReq{
		{Name: "谷", Start: "00:00", End: "07:00", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
		{Name: "峰", Start: "07:00", End: "12:30", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 1},
		{Name: "平", Start: "12:30", End: "24:00", PriceCentsPerKWh: 45, ServiceCentsPerKWh: 1},
	}); err != nil {
		t.Fatalf("aligned periods should be accepted: %v", err)
	}
}

// TestScenarioPlatformAndPileShareSameSlot 场景：
// 平台侧算出的分段费率必须与桩端 48 段映射同口径 ——
// 桩屏显示的档位与账单扣费的档位必须一致。
//
// 桩端按 i*30 分钟匹配，平台侧必须按同样的半小时槽匹配，
// 否则 08:15 这种错位配置下两边会选到不同的时段。
func TestScenarioPlatformAndPileShareSameSlot(t *testing.T) {
	// 配置一个跨整点的时段：谷 00:00-08:30、峰 08:30-24:00
	periods := []TariffPeriod{
		{Name: "谷", Start: "00:00", End: "08:30", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
		{Name: "峰", Start: "08:30", End: "24:00", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 1},
	}
	// 08:29:59 与 08:30:00 属于相邻两个半小时槽，必须命中不同档位
	at0829 := time.Date(2026, 1, 1, 8, 29, 59, 0, time.UTC)
	at0830 := time.Date(2026, 1, 1, 8, 30, 0, 0, time.UTC)
	p1 := periodAt(at0829, periods)
	p2 := periodAt(at0830, periods)
	if p1 == nil || p2 == nil {
		t.Fatalf("period lookup returned nil")
	}
	if p1.Name != "谷" || p2.Name != "峰" {
		t.Fatalf("slot alignment wrong: 08:29 -> %s, 08:30 -> %s", p1.Name, p2.Name)
	}
	// 08:29:59 向下取整到 08:00 槽，仍是谷段
	at0820 := time.Date(2026, 1, 1, 8, 20, 0, 0, time.UTC)
	if p := periodAt(at0820, periods); p == nil || p.Name != "谷" {
		t.Fatalf("08:20 should be in valley slot")
	}
}

// TestScenarioDuplicateEmailRejected 场景：
// 邮箱必须全局唯一 —— 两个账号用同一个邮箱时，登录会命中错误的那个账号。
func TestScenarioDuplicateEmailRejected(t *testing.T) {
	e := newScenarioEnv(t)
	// 用户1 已有邮箱
	if _, err := e.db.Exec(`UPDATE users SET email='dup@test.com' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	// 新建用户占用同一邮箱 → 必须被拒
	code, resp := e.call(e.adminSession, "POST", "/api/users", `{"phone":"13900000077","email":"dup@test.com",
		"password":"Test@123456","name":"重复邮箱","role":"user","tenantId":1}`)
	if code != 409 {
		t.Fatalf("duplicate email should be rejected with 409, got %d %v", code, resp)
	}
	// 换一个邮箱 → 放行
	code, resp = e.call(e.adminSession, "POST", "/api/users", `{"phone":"13900000077","email":"other@test.com",
		"password":"Test@123456","name":"正常邮箱","role":"user","tenantId":1}`)
	if code != 200 {
		t.Fatalf("unique email should be accepted, got %d %v", code, resp)
	}
}

// TestScenarioEmailLoginDoesNotMatchOthersPhone 场景：
// 用邮箱登录时，绝不能命中「手机号恰好等于该邮箱」的其他账号。
//
// 修复前登录查询是 `WHERE phone=? OR email=?`，一条 OR 同时匹配两个字段，
// 命中哪一行取决于 SQLite 执行计划 —— 可能登录到别人账号。
//
// 这里构造：用户 A 手机号 13800000001 / 邮箱 a@test.com；
// 用户 B 手机号恰好是 "b@test.com"、邮箱为空。
// 用 "b@test.com" 登录必须落到用户 B（手机号匹配优先），
// 修复前那条 OR 查询可能命中用户 A。
func TestScenarioEmailLoginDoesNotMatchOthersPhone(t *testing.T) {
	e := newScenarioEnv(t)
	// 给两个账号设置可用的密码哈希
	hash, err := bcrypt.GenerateFromPassword([]byte("Test@123456"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	// 用户 A：手机号 13800000001，邮箱 a@test.com
	if _, err := e.db.Exec(`UPDATE users SET email='a@test.com', password_hash=? WHERE id=1`, string(hash)); err != nil {
		t.Fatal(err)
	}
	// 用户 B：手机号恰好是 "b@test.com"（手机号字段写成邮箱的样子），邮箱为空
	if _, err := e.db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(91,'b@test.com','',?,'用户B','user','active','2026-12-08T00:00:00Z')`, string(hash)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status,created_at)
		VALUES(91,1,91,'user','active','2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	// 用 "b@test.com" 登录：必须落到手机号就是它的那一行（用户 B，id=91）
	code, resp := e.call(Session{}, "POST", "/api/login",
		`{"username":"b@test.com","password":"Test@123456","deviceId":"dev1"}`)
	if code != 200 {
		t.Fatalf("login should succeed, got %d %v", code, resp)
	}
	user := dataOf(t, resp)["user"].(map[string]any)
	gotID := int64(user["id"].(float64))
	if gotID != 91 {
		t.Fatalf("login resolved to wrong account: got user id=%d want 91 (登录必须按手机号精确匹配)", gotID)
	}
	// 反向场景：输入同时是用户 1 的邮箱、又是用户 92 的手机号 —— 意图无法判定，
	// 必须拒绝登录，而不是武断地放行到其中一个账号。
	if _, err := e.db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(92,'a@test.com','other@test.com',?,'用户C','user','active','2026-12-08T00:00:00Z')`, string(hash)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status,created_at)
		VALUES(92,1,92,'user','active','2026-12-08T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	code, resp = e.call(Session{}, "POST", "/api/login",
		`{"username":"a@test.com","password":"Test@123456","deviceId":"dev2"}`)
	if code != 401 {
		t.Fatalf("ambiguous login identifier must be rejected, got %d %v", code, resp)
	}
}

// TestScenarioMigrateUserEmailUniqueClearsDuplicates 场景：
// 存量库里存在重复邮箱时，迁移必须先清掉重复（保留最早注册者）再建唯一索引，
// 否则启动就会因唯一约束失败而起不来。
func TestScenarioMigrateUserEmailUniqueClearsDuplicates(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	// 三个用户用同一个邮箱（最早注册的是 id=1）
	_, _ = db.Exec(`UPDATE users SET email='same@test.com' WHERE id=1`)
	_, _ = db.Exec(`INSERT INTO users(id,phone,email,password_hash,name,role,status,created_at)
		VALUES(91,'13900000091','same@test.com','x','B','user','active','2026-12-08T00:00:00Z'),
		       (92,'13900000092','same@test.com','x','C','user','active','2026-12-08T00:00:00Z')`)

	if err := migrateUserEmailUnique(db); err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	// 最早注册者保留邮箱，其余清空
	var kept, cleared int
	_ = db.QueryRow(`SELECT COUNT(*) FROM users WHERE email='same@test.com'`).Scan(&kept)
	_ = db.QueryRow(`SELECT COUNT(*) FROM users WHERE email='' AND id IN (91,92)`).Scan(&cleared)
	if kept != 1 || cleared != 2 {
		t.Fatalf("duplicate cleanup wrong: kept=%d cleared=%d, want 1/2", kept, cleared)
	}
	// 唯一索引必须存在
	if err := migrateUserEmailUnique(db); err != nil {
		t.Fatalf("second migration (idempotent) failed: %v", err)
	}
	// 迁移后再写入重复邮箱必须失败
	if _, err := db.Exec(`UPDATE users SET email='same@test.com' WHERE id=91`); err == nil {
		t.Fatalf("unique index should reject duplicate email")
	}
}

// decodeBreakdown 解析订单明细 JSON（测试辅助）。
func decodeBreakdown(raw string) (ChargeBreakdown, bool) {
	var bd ChargeBreakdown
	if err := json.Unmarshal([]byte(raw), &bd); err != nil {
		return bd, false
	}
	return bd, true
}
