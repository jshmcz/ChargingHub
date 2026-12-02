package app

import (
	"database/sql"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// TariffPeriod 一个计费时段（电价与服务费单位均为 分/度）。
type TariffPeriod struct {
	ID                   int64
	Name                 string
	Start                string
	End                  string
	PriceCentsPerKWh     int64
	ServiceCentsPerKWh   int64
}

// ChargeBreakdown 结算明细。
type ChargeBreakdown struct {
	EnergyFeeCents  int64             `json:"energyFeeCents"`
	ServiceFeeCents int64             `json:"serviceFeeCents"`
	Mode            string            `json:"mode"`
	Segments        []ChargeSegment   `json:"segments,omitempty"`
	MeteredEnergyWh int64             `json:"meteredEnergyWh"`
	BilledEnergyWh  int64             `json:"billedEnergyWh"`
	LossPercent     float64           `json:"lossPercent"`
	LossEnergyWh    int64             `json:"lossEnergyWh"`
}

// ChargeSegment 单个计费段的明细。
type ChargeSegment struct {
	Period    string `json:"period"`
	From      string `json:"from"`
	To        string `json:"to"`
	EnergyWh       int64  `json:"energyWh"`
	BilledEnergyWh int64  `json:"billedEnergyWh"`
	EnergyFee      int64  `json:"energyFeeCents"`
	ServiceFee     int64  `json:"serviceFeeCents"`
}

// parseHHMM 把 "HH:MM" 转成当天分钟数；解析失败返回 -1。
// 允许 "24:00" 表示当天结束（=1440 分钟），方便配置 22:00-24:00 这类时段。
func parseHHMM(s string) int {
	s = strings.TrimSpace(s)
	if len(s) != 5 || s[2] != ':' {
		return -1
	}
	h, err1 := strconv.Atoi(s[0:2])
	m, err2 := strconv.Atoi(s[3:5])
	if err1 != nil || err2 != nil || m < 0 || m > 59 {
		return -1
	}
	if h == 24 && m == 0 {
		return 1440 // 当天结束，等价于次日 00:00
	}
	if h < 0 || h > 23 {
		return -1
	}
	return h*60 + m
}

// endBound 把结束时刻转成"排他上界"分钟数。
// 结束时间为 XX:59 时视为覆盖到该分钟结束（+1 分钟），兼容
// "06:59 结束、07:00 开始下一段"和"22:00-24:00"两种常见写法。
func endBound(s string) int {
	m := parseHHMM(s)
	if m >= 0 && m%60 == 59 {
		return m + 1
	}
	return m
}

// inPeriod 判断某个时间点（分钟数）是否落在时段内，支持跨天时段（如 22:00-06:00）。
func inPeriod(atMin int, p TariffPeriod) bool {
	start := parseHHMM(p.Start)
	end := endBound(p.End)
	if start < 0 || end < 0 {
		return false
	}
	if end > start {
		return atMin >= start && atMin < end
	}
	if end < start { // 跨天
		return atMin >= start || atMin < end
	}
	return false // start==end 视为空时段
}

// periodAt 返回时间点匹配的时段；未命中返回 nil。多个重叠时段取第一个。
func periodAt(at time.Time, periods []TariffPeriod) *TariffPeriod {
	mins := at.Hour()*60 + at.Minute()
	for i := range periods {
		if inPeriod(mins, periods[i]) {
			return &periods[i]
		}
	}
	return nil
}

// Snapshot 一条电量快照。
type Snapshot struct {
	At          time.Time
	CumulativeWh int64
}

// loadPeriods 读取场站启用的分时资费，按 start_time 排序。
func loadPeriods(db *sql.DB, stationID int64) ([]TariffPeriod, error) {
	rows, err := db.Query(`SELECT id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh
		FROM station_tariffs WHERE station_id=? AND enabled=1 ORDER BY id`, stationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TariffPeriod, 0)
	for rows.Next() {
		var p TariffPeriod
		if err = rows.Scan(&p.ID, &p.Name, &p.Start, &p.End, &p.PriceCentsPerKWh, &p.ServiceCentsPerKWh); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// loadSnapshots 读取订单的电量快照，按时间排序。
func loadSnapshots(db *sql.DB, orderID int64) ([]Snapshot, error) {
	rows, err := db.Query(`SELECT at,cumulative_wh FROM energy_snapshots WHERE order_id=? ORDER BY id`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Snapshot, 0)
	for rows.Next() {
		var atStr string
		var wh int64
		if err = rows.Scan(&atStr, &wh); err != nil {
			return nil, err
		}
		at, e := time.Parse(time.RFC3339, atStr)
		if e != nil {
			continue
		}
		out = append(out, Snapshot{At: at, CumulativeWh: wh})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, rows.Err()
}

// billedWh 按场站损耗百分比把表计电量放大为计费电量，四舍五入到 Wh。
// lossPercent 为百分数（如 5 表示 5%），负数按 0 处理。
func billedWh(meteredWh int64, lossPercent float64) int64 {
	if meteredWh <= 0 {
		return 0
	}
	if lossPercent <= 0 {
		return meteredWh
	}
	return int64(math.Round(float64(meteredWh) * (1 + lossPercent/100)))
}

// calcCharge 计算一笔订单的费用。
// mode: "flat" 用统一电价；"tou" 用分时资费+快照。
// energyWh 为设备表计总电量，defPrice/defService 为场站默认电价与默认服务费（分/度）。
// lossPercent 为场站损耗百分比，计费电量 = 表计电量 × (1 + 损耗%)。
func calcCharge(db *sql.DB, orderID, stationID, energyWh int64, mode string, defPrice, defService int64, lossPercent float64) (ChargeBreakdown, error) {
	bd := ChargeBreakdown{
		Mode: mode, Segments: make([]ChargeSegment, 0),
		MeteredEnergyWh: energyWh,
		BilledEnergyWh:  billedWh(energyWh, lossPercent),
		LossPercent:     lossPercent,
	}
	bd.LossEnergyWh = bd.BilledEnergyWh - bd.MeteredEnergyWh
	if mode != "tou" {
		bd.EnergyFeeCents = bd.BilledEnergyWh * defPrice / 1000
		bd.ServiceFeeCents = bd.BilledEnergyWh * defService / 1000
		return bd, nil
	}

	periods, err := loadPeriods(db, stationID)
	if err != nil {
		return bd, err
	}
	snaps, err := loadSnapshots(db, orderID)
	if err != nil {
		return bd, err
	}

	// 没有有效快照（老订单/设备未上报轨迹）时回退到统一电价，避免漏算。
	if len(snaps) < 2 {
		bd.EnergyFeeCents = bd.BilledEnergyWh * defPrice / 1000
		bd.ServiceFeeCents = bd.BilledEnergyWh * defService / 1000
		bd.Mode = "flat_fallback"
		return bd, nil
	}

	// 从第二条快照起，差值归入"上一条时间点"所属时段。
	base := snaps[0].CumulativeWh
	for i := 1; i < len(snaps); i++ {
		delta := snaps[i].CumulativeWh - snaps[i-1].CumulativeWh
		if delta <= 0 {
			continue
		}
		p := periodAt(snaps[i-1].At, periods)
		price, svc, name := defPrice, defService, "默认"
		if p != nil {
			price, svc, name = p.PriceCentsPerKWh, p.ServiceCentsPerKWh, p.Name
		}
		billedDelta := billedWh(delta, lossPercent)
		ef := billedDelta * price / 1000
		sf := billedDelta * svc / 1000
		bd.EnergyFeeCents += ef
		bd.ServiceFeeCents += sf
		bd.Segments = append(bd.Segments, ChargeSegment{
			Period: name,
			From:   snaps[i-1].At.Format("01-02 15:04"),
			To:     snaps[i].At.Format("01-02 15:04"),
			EnergyWh: delta, BilledEnergyWh: billedDelta, EnergyFee: ef, ServiceFee: sf,
		})
	}
	// 若快照累计值与总电量不一致（如最后一段未上报），补差额到默认电价，确保不漏扣。
	covered := snaps[len(snaps)-1].CumulativeWh - base
	if energyWh > covered {
		gap := energyWh - covered
		billedGap := billedWh(gap, lossPercent)
		ef := billedGap * defPrice / 1000
		sf := billedGap * defService / 1000
		bd.EnergyFeeCents += ef
		bd.ServiceFeeCents += sf
		bd.Segments = append(bd.Segments, ChargeSegment{
			Period: "默认", From: snaps[len(snaps)-1].At.Format("01-02 15:04"), To: "结算",
			EnergyWh: gap, BilledEnergyWh: billedGap, EnergyFee: ef, ServiceFee: sf,
		})
	}
	return bd, nil
}

// detailJSON 把明细序列化为 JSON 字符串存库。
func detailJSON(bd ChargeBreakdown) string {
	b, err := json.Marshal(bd)
	if err != nil {
		return ""
	}
	return string(b)
}
