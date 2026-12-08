package app

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func TestParseHHMM(t *testing.T) {
	cases := map[string]int{"00:00": 0, "08:30": 510, "23:59": 1439, "24:00": 1440, "bad": -1, "24:01": -1, "25:00": -1}
	for in, want := range cases {
		if got := parseHHMM(in); got != want {
			t.Errorf("parseHHMM(%q)=%d want %d", in, got, want)
		}
	}
}

func TestInPeriodCrossDay(t *testing.T) {
	valley := TariffPeriod{Name: "谷", Start: "22:00", End: "06:00"}
	if !inPeriod(22*60, valley) || !inPeriod(2*60, valley) || inPeriod(12*60, valley) {
		t.Errorf("cross-day period match wrong")
	}
	peak := TariffPeriod{Name: "峰", Start: "08:00", End: "22:00"}
	if !inPeriod(8*60, peak) || inPeriod(7*60, peak) || inPeriod(22*60, peak) {
		t.Errorf("normal period match wrong")
	}
	// 24:00 作为结束：22:00-24:00 应覆盖 22:00~23:59，不覆盖 00:00
	toMidnight := TariffPeriod{Name: "峰", Start: "22:00", End: "24:00"}
	if !inPeriod(22*60, toMidnight) || !inPeriod(23*60+59, toMidnight) || inPeriod(0, toMidnight) {
		t.Errorf("24:00 end period match wrong")
	}
	// 00:00-24:00 表示全天
	wholeDay := TariffPeriod{Name: "平", Start: "00:00", End: "24:00"}
	if !inPeriod(0, wholeDay) || !inPeriod(23*60+59, wholeDay) {
		t.Errorf("00:00-24:00 should cover whole day")
	}
	// XX:59 结束应覆盖到该分钟结束（06:59 结束含 06:59 这一分钟）
	to0659 := TariffPeriod{Name: "谷", Start: "00:00", End: "06:59"}
	if !inPeriod(6*60+59, to0659) {
		t.Errorf("XX:59 end should include that minute")
	}
}

func TestValidatePeriodsXx59(t *testing.T) {
	// 模拟常见的 5 段 XX:59 写法，应完整覆盖全天、无重叠无空隙
	periods := []tariffPeriodReq{
		{Name: "谷", Start: "00:00", End: "06:59", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
		{Name: "峰", Start: "07:00", End: "10:59", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 1},
		{Name: "谷", Start: "11:00", End: "12:59", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
		{Name: "峰", Start: "13:00", End: "21:59", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 1},
		{Name: "谷", Start: "22:00", End: "23:59", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 1},
	}
	if err := validatePeriods(periods); err != nil {
		t.Errorf("XX:59 periods should be valid, got: %v", err)
	}
}

func newTariffTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestCalcChargeFlat(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	// 单一模式：5000Wh × 150分/度 = 750分；服务费 5000×50/1000=250分
	bd, err := calcCharge(db, 1, 1, 5000, "flat", 150, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if bd.EnergyFeeCents != 750 || bd.ServiceFeeCents != 250 {
		t.Fatalf("flat: got energy=%d service=%d", bd.EnergyFeeCents, bd.ServiceFeeCents)
	}
}

func TestCalcChargeTouWithSnapshots(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	// 场站 1，分时段：峰 08:00-22:00 电价200服务费100；谷 22:00-06:00 电价80服务费20
	_, _ = db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at) VALUES
		(1,'峰','08:00','22:00',200,100,1,'2026-01-01T00:00:00Z'),
		(1,'谷','22:00','06:00',80,20,1,'2026-01-01T00:00:00Z')`)
	// 订单 1 的快照：
	// 10:00 累计 0Wh
	// 11:00 累计 3000Wh  → 差 3000Wh 归峰段(10:00) → 电费 3000*200/1000=600，服务费 3000*100/1000=300
	// 23:00 累计 5000Wh  → 差 2000Wh 归峰段(11:00) → 电费 400，服务费 200
	// 00:30 累计 8000Wh  → 差 3000Wh 归谷段(23:00) → 电费 240，服务费 60
	snaps := []struct {
		at string
		wh int64
	}{
		{"2026-01-01T10:00:00+08:00", 0},
		{"2026-01-01T11:00:00+08:00", 3000},
		{"2026-01-01T23:00:00+08:00", 5000},
		{"2026-01-02T00:30:00+08:00", 8000},
	}
	for _, s := range snaps {
		_, _ = db.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(1,?,?)`, s.at, s.wh)
	}
	// 总电量 8000Wh
	bd, err := calcCharge(db, 1, 1, 8000, "tou", 150, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantEnergy := int64(600 + 400 + 240)
	wantService := int64(300 + 200 + 60)
	if bd.EnergyFeeCents != wantEnergy || bd.ServiceFeeCents != wantService {
		t.Fatalf("tou: got energy=%d service=%d, want %d/%d; segments=%+v",
			bd.EnergyFeeCents, bd.ServiceFeeCents, wantEnergy, wantService, bd.Segments)
	}
	if len(bd.Segments) != 3 {
		t.Fatalf("want 3 segments, got %d", len(bd.Segments))
	}
	// 谷段那条明细的服务费应为 60
	if bd.Segments[2].ServiceFee != 60 || bd.Segments[2].Period != "谷" {
		t.Fatalf("valley segment wrong: %+v", bd.Segments[2])
	}
}

func TestCalcChargeTouFallbackNoSnapshots(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	// 分时模式但无快照 → 回退到统一电价
	bd, err := calcCharge(db, 1, 1, 5000, "tou", 150, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if bd.Mode != "flat_fallback" || bd.EnergyFeeCents != 750 || bd.ServiceFeeCents != 250 {
		t.Fatalf("fallback: %+v", bd)
	}
}

func TestBilledWh(t *testing.T) {
	cases := []struct {
		metered int64
		loss    float64
		want    int64
	}{
		{5000, 0, 5000},
		{5000, 5, 5250},
		{1000, 2.5, 1025},
		{1001, 5, 1051}, // 1051.05 四舍五入
		{5000, -1, 5000},
		{0, 10, 0},
	}
	for _, c := range cases {
		if got := billedWh(c.metered, c.loss); got != c.want {
			t.Errorf("billedWh(%d,%v)=%d want %d", c.metered, c.loss, got, c.want)
		}
	}
}

func TestCalcChargeFlatWithLoss(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	// 表计 5000Wh，损耗 5% → 计费 5250Wh
	bd, err := calcCharge(db, 1, 1, 5000, "flat", 150, 50, 5)
	if err != nil {
		t.Fatal(err)
	}
	if bd.MeteredEnergyWh != 5000 || bd.BilledEnergyWh != 5250 || bd.LossEnergyWh != 250 || bd.LossPercent != 5 {
		t.Fatalf("loss fields wrong: %+v", bd)
	}
	if bd.EnergyFeeCents != 5250*150/1000 || bd.ServiceFeeCents != 5250*50/1000 {
		t.Fatalf("loss charge wrong: %+v", bd)
	}
}

func TestCalcChargeTouWithLoss(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at) VALUES
		(1,'峰','08:00','22:00',200,100,1,'2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES
		(1,'2026-01-01T10:00:00+08:00',0),(1,'2026-01-01T11:00:00+08:00',3000)`)
	// 差值 3000Wh，损耗 10% → 每段计费 3300Wh；电费 660，服务费 330
	bd, err := calcCharge(db, 1, 1, 3000, "tou", 150, 50, 10)
	if err != nil {
		t.Fatal(err)
	}
	if bd.BilledEnergyWh != 3300 || bd.EnergyFeeCents != 660 || bd.ServiceFeeCents != 330 {
		t.Fatalf("tou loss charge wrong: %+v", bd)
	}
	if len(bd.Segments) != 1 || bd.Segments[0].BilledEnergyWh != 3300 || bd.Segments[0].EnergyWh != 3000 {
		t.Fatalf("segment loss wrong: %+v", bd.Segments)
	}
}

func TestCalcChargeTouGapFills(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at) VALUES
		(1,'峰','08:00','22:00',200,100,1,'2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES
		(1,'2026-01-01T10:00:00+08:00',0),(1,'2026-01-01T11:00:00+08:00',3000)`)
	// 总电量 5000，但快照只覆盖 3000，剩余 2000 应按默认电价 150/服务费50 补齐
	bd, err := calcCharge(db, 1, 1, 5000, "tou", 150, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if bd.EnergyFeeCents != 3000*200/1000+2000*150/1000 || bd.ServiceFeeCents != 3000*100/1000+2000*50/1000 {
		t.Fatalf("gap fill: %+v", bd)
	}
}

// TestValidatePeriodsRejectsSameNameDifferentPrice 回归：同名时段价格必须一致。
//
// 云快充 0x0A 只尖/峰/平/谷四档费率槽，同名的两段若电价/服务费不同，
// 桩屏只能显示其中一档，与平台按时间匹配算出的账单必然对不上。
// 平台侧 calcCharge 用 slice 支持同名多段且价格不同，因此必须在配置入口拦住，
// 否则「桩屏价 ≠ 扣费价」的钱款争议由平台独自承担。
func TestValidatePeriodsRejectsSameNameDifferentPrice(t *testing.T) {
	periods := []tariffPeriodReq{
		{Name: "谷", Start: "00:00", End: "07:00", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 10},
		{Name: "峰", Start: "07:00", End: "12:00", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 10},
		// 同名「峰」但价格不同 —— 协议无法表达，必须拒绝
		{Name: "峰", Start: "12:00", End: "22:00", PriceCentsPerKWh: 88, ServiceCentsPerKWh: 10},
		{Name: "谷", Start: "22:00", End: "24:00", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 10},
	}
	if err := validatePeriods(periods); err == nil {
		t.Fatalf("same period name with different price should be rejected")
	}
}

// TestValidatePeriodsAllowsSameNameSamePrice 同名同价必须放行（早峰/晚峰常见写法）。
func TestValidatePeriodsAllowsSameNameSamePrice(t *testing.T) {
	periods := []tariffPeriodReq{
		{Name: "谷", Start: "00:00", End: "07:00", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 10},
		{Name: "峰", Start: "07:00", End: "12:00", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 10},
		{Name: "峰", Start: "12:00", End: "22:00", PriceCentsPerKWh: 58, ServiceCentsPerKWh: 10},
		{Name: "谷", Start: "22:00", End: "24:00", PriceCentsPerKWh: 38, ServiceCentsPerKWh: 10},
	}
	if err := validatePeriods(periods); err != nil {
		t.Fatalf("same period name with same price should be allowed, got: %v", err)
	}
}
