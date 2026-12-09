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
	ID                 int64
	Name               string
	Start              string
	End                string
	PriceCentsPerKWh   int64
	ServiceCentsPerKWh int64
}

// TariffSnapshot 建单瞬间冻结的费率快照。
//
// 为什么需要快照：
//
// 结算时若从 stations 读当前电价/服务费/损耗率，充电期间改价就会追溯影响
// 进行中的订单 —— 用户按 1.5 元/度启动，运营中途调到 2.0 元/度，
// 这笔已经充完的订单被按 2.0 元结算，用户看到账单直接投诉。
// 商业常识是「按下单时的价计费」，快照就是把这个约定落到代码里。
//
// 分时时段表同样要快照：运营中途调整尖/峰/平/谷的时段划分或价格，
// 不应改变已经开始的订单的计费口径。
type TariffSnapshot struct {
	Mode               string         `json:"mode"`
	PriceCentsPerKWh   int64          `json:"priceCentsPerKwh"`
	ServiceCentsPerKWh int64          `json:"serviceCentsPerKwh"`
	LossPercent        float64        `json:"lossPercent"`
	Periods            []TariffPeriod `json:"periods,omitempty"`
	// 场站级计费规则同样在建单瞬间冻结。
	//
	// 与电价/服务费一样属于「按下单时的约定」：运营中途调整免单时长、
	// 起步价或封顶价，不应改变已经开始的订单的计费口径。
	// 老订单的快照 JSON 里没有这三个字段，反序列化为 0，即不生效 —— 
	// 与「老订单回退读当前费率」的既有兼容策略一致。
	FreeMinutes int   `json:"freeMinutes,omitempty"`
	MinFeeCents int64 `json:"minFeeCents,omitempty"`
	MaxFeeCents int64 `json:"maxFeeCents,omitempty"`
}

// loadStationTariff 读取场站当前的费率配置与分时时段表。
func loadStationTariff(q querier, stationID int64) (TariffSnapshot, error) {
	snap := TariffSnapshot{}
	err := q.QueryRow(`SELECT tariff_mode,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,
		COALESCE(free_minutes,0),COALESCE(min_fee_cents,0),COALESCE(max_fee_cents,0)
		FROM stations WHERE id=?`, stationID).
		Scan(&snap.Mode, &snap.PriceCentsPerKWh, &snap.ServiceCentsPerKWh, &snap.LossPercent,
			&snap.FreeMinutes, &snap.MinFeeCents, &snap.MaxFeeCents)
	if err != nil {
		return snap, err
	}
	if snap.Mode == "tou" {
		periods, perr := loadPeriods(q, stationID)
		if perr != nil {
			return snap, perr
		}
		snap.Periods = periods
	}
	return snap, nil
}

// snapshotJSON 把费率快照序列化为 JSON；失败返回空串（表示「无快照」）。
func snapshotJSON(snap TariffSnapshot) string {
	if snap.Mode == "" {
		return ""
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return ""
	}
	return string(b)
}

// parseSnapshot 解析订单上的费率快照。
//
// 老订单没有快照（空串），返回 ok=false，调用方回退到场站当前费率。
func parseSnapshot(raw string) (TariffSnapshot, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TariffSnapshot{}, false
	}
	var snap TariffSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return TariffSnapshot{}, false
	}
	if snap.Mode == "" {
		return TariffSnapshot{}, false
	}
	return snap, true
}

// ChargeBreakdown 结算明细。
type ChargeBreakdown struct {
	EnergyFeeCents  int64           `json:"energyFeeCents"`
	ServiceFeeCents int64           `json:"serviceFeeCents"`
	Mode            string          `json:"mode"`
	Segments        []ChargeSegment `json:"segments,omitempty"`
	MeteredEnergyWh int64           `json:"meteredEnergyWh"`
	BilledEnergyWh  int64           `json:"billedEnergyWh"`
	LossPercent     float64         `json:"lossPercent"`
	LossEnergyWh    int64           `json:"lossEnergyWh"`
	// FeeAdjust 场站级计费规则（免单/起步/封顶）的调整记录，
	// 写入 tariff_detail 便于运营对账「这笔为什么是这个价」。
	FeeAdjust FeeAdjust `json:"feeAdjust,omitempty"`
}

// ChargeSegment 单个计费段的明细。
type ChargeSegment struct {
	Period         string `json:"period"`
	From           string `json:"from"`
	To             string `json:"to"`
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

// slotMinutes 是分时计费的对齐粒度（分钟）。
//
// 云快充 V1.6 的 0x0A 计费模型只有 48 个半小时段（00:00 起每 30 分钟一段），
// 桩屏只能按 :00 / :30 切换费率。若平台按分钟精确匹配时段（配置成 08:15-12:15），
// 平台在 08:15 切换、桩屏在 08:00 或 08:30 切换 —— 同一段时间两边显示不同电价，
// 用户看到「桩屏 1.5 元、账单 2.0 元」的钱款争议。
//
// 因此平台侧统一把时刻向下取整到半小时槽再匹配时段，
// 与桩端的 48 段映射严格同口径，保证「桩屏显示价 = 平台扣费价」。
const slotMinutes = 30

// periodAt 返回时间点匹配的时段；未命中返回 nil。多个重叠时段取第一个。
//
// 时刻会先向下取整到半小时槽（与桩端 48 段口径一致，见 slotMinutes）。
func periodAt(at time.Time, periods []TariffPeriod) *TariffPeriod {
	mins := at.Hour()*60 + at.Minute()
	mins = mins / slotMinutes * slotMinutes
	for i := range periods {
		if inPeriod(mins, periods[i]) {
			return &periods[i]
		}
	}
	return nil
}

// Snapshot 一条电量快照。
type Snapshot struct {
	At           time.Time
	CumulativeWh int64
}

// querier 是 *sql.DB 与 *sql.Tx 都满足的查询接口。
// 费率读取需要同时支持「事务内读」（建单冻结快照）与「事务外读」（查配置）。
type querier interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// loadPeriods 读取场站启用的分时资费，按 start_time 排序。
func loadPeriods(q querier, stationID int64) ([]TariffPeriod, error) {
	rows, err := q.Query(`SELECT id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh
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
//
// 接收 querier 而不是 *sql.DB：实时扣费要在**事务内**算账，
// 而 DB 连接池只有 1 个连接 —— 事务持有连接时再走 db.Query 会直接死锁。
func loadSnapshots(q querier, orderID int64) ([]Snapshot, error) {
	rows, err := q.Query(`SELECT at,cumulative_wh FROM energy_snapshots WHERE order_id=? ORDER BY id`, orderID)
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
//
// snap 是建单瞬间冻结的费率快照（电价/服务费/损耗率/分时时段表）。
// 结算必须用快照而不是场站当前费率，否则充电期间改价会追溯影响进行中的订单。
//
// energyWh 为设备表计总电量（0x3B 权威终值）。
//
// 接收 querier 而不是 *sql.DB：实时扣费要在**事务内**算账，
// 而 DB 连接池只有 1 个连接 —— 事务持有连接时再走 db.Query 会直接死锁。
//
// 取整口径（关键）：
//
//	早期实现是「每段各自整除」—— 每段都做一次 Wh*price/1000 的整数除法，
//	每段最多丢 0.999 分，48 段累计可少收约 24 分/单，且与 flat 模式
//	（总量×单价/1000 只整除一次）口径不一致。
//	现在改为：各段累加「分子」（Wh×分/度），最后统一除以 1000；
//	每段的展示金额用累计分子做差得到，因此各段之和恰好等于总额，一分不丢。
func calcCharge(q querier, orderID, energyWh int64, snap TariffSnapshot) (ChargeBreakdown, error) {
	mode := snap.Mode
	defPrice := snap.PriceCentsPerKWh
	defService := snap.ServiceCentsPerKWh
	lossPercent := snap.LossPercent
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

	periods := snap.Periods
	snaps, err := loadSnapshots(q, orderID)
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

	// 先算出各段的表计电量与适用价格，再统一做计费电量分配与取整。
	type rawSeg struct {
		delta      int64
		price, svc int64
		name       string
		from, to   string
	}
	raw := make([]rawSeg, 0, len(snaps))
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
		raw = append(raw, rawSeg{
			delta: delta, price: price, svc: svc, name: name,
			from: snaps[i-1].At.Format("01-02 15:04"), to: snaps[i].At.Format("01-02 15:04"),
		})
	}
	// 若快照累计值与总电量不一致（如最后一段未上报），补差额到默认电价，确保不漏扣。
	covered := snaps[len(snaps)-1].CumulativeWh - base
	if energyWh > covered {
		gap := energyWh - covered
		raw = append(raw, rawSeg{
			delta: gap, price: defPrice, svc: defService, name: "默认",
			from: snaps[len(snaps)-1].At.Format("01-02 15:04"), to: "结算",
		})
	}
	if len(raw) == 0 {
		bd.EnergyFeeCents = bd.BilledEnergyWh * defPrice / 1000
		bd.ServiceFeeCents = bd.BilledEnergyWh * defService / 1000
		bd.Mode = "flat_fallback"
		return bd, nil
	}

	// 计费电量分配：各段按「表计电量 × (1+损耗%)」四舍五入，
	// 最后一段吸收余量，使各段之和恰好等于总计费电量 ——
	// 这样 TOU 模式的总计费电量与 flat 模式完全一致。
	billedDeltas := make([]int64, len(raw))
	assigned := int64(0)
	for i := range raw {
		if i == len(raw)-1 {
			break
		}
		billedDeltas[i] = billedWh(raw[i].delta, lossPercent)
		assigned += billedDeltas[i]
	}
	last := len(raw) - 1
	residual := bd.BilledEnergyWh - assigned
	if residual < 0 {
		residual = 0
	}
	billedDeltas[last] = residual

	// 费用：累加分子后统一整除一次，各段展示金额用累计分子做差。
	var energyNum, serviceNum int64
	var energyCents, serviceCents int64
	for i := range raw {
		energyNum += billedDeltas[i] * raw[i].price
		serviceNum += billedDeltas[i] * raw[i].svc
		segEnergy := energyNum/1000 - energyCents
		segService := serviceNum/1000 - serviceCents
		energyCents = energyNum / 1000
		serviceCents = serviceNum / 1000
		bd.EnergyFeeCents += segEnergy
		bd.ServiceFeeCents += segService
		bd.Segments = append(bd.Segments, ChargeSegment{
			Period:   raw[i].name,
			From:     raw[i].from,
			To:       raw[i].to,
			EnergyWh: raw[i].delta, BilledEnergyWh: billedDeltas[i],
			EnergyFee: segEnergy, ServiceFee: segService,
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
