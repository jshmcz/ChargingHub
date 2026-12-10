package app

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// minStopThresholdCents 断电阈值硬下限（20 元）。
// 低于这个值时，实时扣减会把余额花到见底才断电，
// 与「充电流程始终给用户留一笔余量」的设计相悖。
const minStopThresholdCents int64 = 2000

type Station struct {
	ID                    int64
	TenantID              int64
	Name                  string
	Address               string
	AreaCode              string
	AreaName              string
	DefaultStartTime      string
	StartThresholdCents   int64
	StopThresholdCents    int64
	WarnThresholdCents    int64
	SettlementTimeoutHrs  int64
	PriceCentsPerKWh      int64
	ServiceFeeCentsPerKWh int64
	LossPercent           float64
	TariffMode            string
	// PreAuthCents 启动充电时预扣冻结的金额（分），0 = 不预扣。
	PreAuthCents int64
	// MaxOverdraftCents 本场站允许的最大透支额度（分），0 = 用全局默认。
	MaxOverdraftCents int64
	// ContactPhone 场站对外联系电话。
	ContactPhone string
	// BusinessHours 营业时间描述，如「00:00-24:00」。
	BusinessHours string
	// Lng / Lat 场站经纬度（度）。0 表示未知坐标。
	Lng float64
	Lat float64
	// FreeMinutes 免单时长（分钟）：用户在免单时长内结束充电不扣电费。
	FreeMinutes int
	// MinFeeCents 起步价（分）：订单电费低于此值按此值收。
	MinFeeCents int64
	// MaxFeeCents 封顶价（分）：单笔订单费用上限，0 = 不封顶。
	MaxFeeCents int64
	Status      string
}

type tariffPeriodReq struct {
	Name               string `json:"name"`
	Start              string `json:"start"`
	End                string `json:"end"`
	PriceCentsPerKWh   int64  `json:"priceCentsPerKwh"`
	ServiceCentsPerKWh int64  `json:"serviceCentsPerKwh"`
}

type stationReq struct {
	TenantID              int64             `json:"tenantId"`
	Name                  string            `json:"name"`
	Address               string            `json:"address"`
	AreaCode              string            `json:"areaCode"`
	AreaName              string            `json:"areaName"`
	DefaultStartTime      string            `json:"defaultStartTime"`
	StartThresholdCents   int64             `json:"startThresholdCents"`
	StopThresholdCents    int64             `json:"stopThresholdCents"`
	WarnThresholdCents    int64             `json:"warnThresholdCents"`
	SettlementTimeoutHrs  int64             `json:"settlementTimeoutHours"`
	PriceCentsPerKWh      int64             `json:"priceCentsPerKwh"`
	ServiceFeeCentsPerKWh int64             `json:"serviceFeeCentsPerKwh"`
	LossPercent           float64           `json:"lossPercent"`
	TariffMode            string            `json:"tariffMode"`
	PreAuthCents          int64             `json:"preAuthCents"`
	MaxOverdraftCents     int64             `json:"maxOverdraftCents"`
	ContactPhone          string            `json:"contactPhone"`
	BusinessHours         string            `json:"businessHours"`
	Lng                   float64           `json:"lng"`
	Lat                   float64           `json:"lat"`
	FreeMinutes           int               `json:"freeMinutes"`
	MinFeeCents           int64             `json:"minFeeCents"`
	MaxFeeCents           int64             `json:"maxFeeCents"`
	Periods               []tariffPeriodReq `json:"periods"`
	Status                string            `json:"status"`
}

func normalizeStation(req *stationReq) {
	req.Name = strings.TrimSpace(req.Name)
	req.ContactPhone = strings.TrimSpace(req.ContactPhone)
	req.BusinessHours = strings.TrimSpace(req.BusinessHours)
	// 免单时长：负数无意义，0 = 不免单。上限 24 小时。
	if req.FreeMinutes < 0 {
		req.FreeMinutes = 0
	}
	if req.FreeMinutes > 24*60 {
		req.FreeMinutes = 24 * 60
	}
	// 起步价 / 封顶价：负数无意义；0 = 不启用。
	if req.MinFeeCents < 0 {
		req.MinFeeCents = 0
	}
	if req.MaxFeeCents < 0 {
		req.MaxFeeCents = 0
	}
	// 起步价不能高于封顶价，否则两者同时生效时逻辑矛盾。
	if req.MaxFeeCents > 0 && req.MinFeeCents > req.MaxFeeCents {
		req.MinFeeCents = req.MaxFeeCents
	}
	// 经纬度合法范围：纬度 [-90, 90]，经度 [-180, 180]。
	if req.Lng < -180 || req.Lng > 180 {
		req.Lng = 0
	}
	if req.Lat < -90 || req.Lat > 90 {
		req.Lat = 0
	}
	if req.DefaultStartTime == "" {
		req.DefaultStartTime = "22:00"
	}
	if req.StartThresholdCents <= 0 {
		req.StartThresholdCents = 5000
	}
	// 断电阈值强制不低于 20 元。
	// 充电过程中余额实时扣减，阈值是「给用户留多少钱」的底线。
	// 若允许配成 0/1 分，余额会被扣到见底才断电，等于开了免费充电窗口；
	// 这个值必须在写入侧就卡死，不能只靠默认值的偶然正确。
	if req.StopThresholdCents < minStopThresholdCents {
		req.StopThresholdCents = minStopThresholdCents
	}
	if req.WarnThresholdCents <= 0 {
		req.WarnThresholdCents = 3000
	}
	if req.SettlementTimeoutHrs <= 0 {
		req.SettlementTimeoutHrs = 24
	}
	if req.PriceCentsPerKWh <= 0 {
		req.PriceCentsPerKWh = 150
	}
	// 电价上限 1000 元/度（100000 分/度）。没有上限时，
	// 电量 × 电价的乘积可能溢出 int64 变成负数，
	// 结算时 balance - amount 反而增加余额，可被用来套现。
	if req.PriceCentsPerKWh > maxPriceCentsPerKWh {
		req.PriceCentsPerKWh = maxPriceCentsPerKWh
	}
	if req.TariffMode != "tou" {
		req.TariffMode = "flat"
	}
	if req.ServiceFeeCentsPerKWh < 0 {
		req.ServiceFeeCentsPerKWh = 0
	}
	if req.ServiceFeeCentsPerKWh > maxPriceCentsPerKWh {
		req.ServiceFeeCentsPerKWh = maxPriceCentsPerKWh
	}
	if req.LossPercent < 0 {
		req.LossPercent = 0
	}
	if req.LossPercent > 100 {
		req.LossPercent = 100
	}
	// 预扣金额上限 10 万元，防止误填把用户余额一次性冻结光。
	if req.PreAuthCents < 0 {
		req.PreAuthCents = 0
	}
	if req.PreAuthCents > maxPreAuthCents {
		req.PreAuthCents = maxPreAuthCents
	}
	// 透支额度上限 10 万元；0 表示沿用全局默认。
	if req.MaxOverdraftCents < 0 {
		req.MaxOverdraftCents = 0
	}
	if req.MaxOverdraftCents > maxOverdraftCentsLimit {
		req.MaxOverdraftCents = maxOverdraftCentsLimit
	}
}

// stationStatuses 是 stations.status 的合法取值。
//
// 取值域必须有白名单（P2）：此前任何字符串都能写进去，
// 而 listStations / 业务判定（st.Status != "active" 就停用）都按字面量比较。
// 写入一个 "Active"（大写 A）会让场站既不"是 active"（被判停用）
// 又不是任何已知状态 —— 现场表现是「场站莫名其妙不能用了，且后台改不回来」。
var stationStatuses = map[string]bool{
	"active":   true,
	"disabled": true,
}

// userStatuses 是 users.status / tenant_users.status 的合法取值。
var userStatuses = map[string]bool{
	"active":   true,
	"disabled": true,
	"inactive": true,
}

// tenantStatuses 是 tenants.status 的合法取值。
var tenantStatuses = map[string]bool{
	"active":    true,
	"disabled":  true,
	"suspended": true,
}

// maxPreAuthCents 单笔预扣金额上限（分），即 10 万元。
const maxPreAuthCents = 10_000_000

// maxOverdraftCentsLimit 场站可配置的最大透支额度上限（分），即 10 万元。
const maxOverdraftCentsLimit = 10_000_000

// maxPriceCentsPerKWh 电价/服务费上限（分/度），即 1000 元/度。
const maxPriceCentsPerKWh = 100000

// maxWalletAmountCents 单次充值/退款金额上限（分），即 100 万元。
const maxWalletAmountCents = 100_000_000

// validatePeriods 校验分时段配置：时段合法且必须覆盖全天 24 分钟（无缝隙、无重叠）。
func validatePeriods(periods []tariffPeriodReq) error {
	if len(periods) == 0 {
		return fail(400, "分时模式必须配置至少一个时段")
	}
	// 用 1440 个布尔位标记覆盖情况。
	covered := make([]bool, 1440)
	// 同名时段的价格必须一致：协议 0x0A 只有尖/峰/平/谷四档费率槽，
	// 同名的两段若电价/服务费不同，桩屏只能显示其中一档，
	// 与平台按时间匹配算出的账单必然对不上（钱款争议）。
	seenPrice := make(map[string]tariffPeriodReq)
	for _, p := range periods {
		// 云快充 V1.6 的 48 段费率只支持尖/峰/平/谷四类，自定义名称无法下发给桩，
		// 会导致桩屏幕费率与平台账单不一致，故在入口处限制为四个标准名称。
		name := strings.TrimSpace(p.Name)
		if name != "尖" && name != "峰" && name != "平" && name != "谷" {
			return fail(400, "时段名称必须为 尖 / 峰 / 平 / 谷 之一")
		}
		if prev, ok := seenPrice[name]; ok {
			if prev.PriceCentsPerKWh != p.PriceCentsPerKWh || prev.ServiceCentsPerKWh != p.ServiceCentsPerKWh {
				return fail(400, "时段「"+name+"」出现多次但电价/服务费不同：协议每档费率只能下发一个价格，请统一为同一价格")
			}
		} else {
			seenPrice[name] = p
		}
		start, end := parseHHMM(p.Start), endBound(p.End)
		if start < 0 || parseHHMM(p.End) < 0 {
			return fail(400, "时段时间格式必须为 HH:MM（结束可为 24:00）")
		}
		if start >= 1440 {
			return fail(400, "时段开始时间不能为 24:00")
		}
		// 30 分钟对齐校验。
		//
		// 协议 0x0A 的计费模型只有 48 个半小时段（00:00 起每 30 分钟一段），
		// 桩屏只能按 :00 / :30 切换费率。若时段边界不对齐（如 08:15-12:15），
		// 平台按分钟匹配、桩屏按半小时段匹配，同一段时间两边显示不同电价，
		// 用户看到「桩屏 1.5 元、账单 2.0 元」的钱款争议。
		//
		// 这里用「有效边界」判断：结束时间 06:59 等价于 07:00（endBound 会 +1），
		// 属于对齐写法，放行；06:15 这类真正的错位才拒绝。
		if start%slotMinutes != 0 {
			return fail(400, "时段「"+name+"」的开始时间 "+p.Start+" 必须对齐到半小时（:00 或 :30），"+
				"否则桩屏按半小时段切换、平台按分钟匹配，两边显示的电价不一致")
		}
		if end%slotMinutes != 0 {
			return fail(400, "时段「"+name+"」的结束时间 "+p.End+" 必须对齐到半小时（:00 或 :30），"+
				"否则桩屏按半小时段切换、平台按分钟匹配，两边显示的电价不一致")
		}
		if p.PriceCentsPerKWh <= 0 {
			return fail(400, "时段电价必须大于 0")
		}
		if p.PriceCentsPerKWh > maxPriceCentsPerKWh {
			return fail(400, "时段电价超出上限")
		}
		if p.ServiceCentsPerKWh < 0 {
			return fail(400, "服务费不能为负数")
		}
		if p.ServiceCentsPerKWh > maxPriceCentsPerKWh {
			return fail(400, "时段服务费超出上限")
		}
		// 逐分钟标记（跨天时 end 加 1440）。
		e := end
		if e <= start {
			e += 1440
		}
		for m := start; m < e; m++ {
			idx := m
			if idx >= 1440 {
				idx -= 1440
			}
			if covered[idx] {
				return fail(400, "时段之间存在重叠，请检查配置")
			}
			covered[idx] = true
		}
	}
	for _, ok := range covered {
		if !ok {
			return fail(400, "分时段必须覆盖全天 24 小时，存在未覆盖的时间段")
		}
	}
	return nil
}

// savePeriods 覆盖式保存场站分时段配置。
func (a *App) savePeriods(stationID int64, periods []tariffPeriodReq) error {
	tx, err := a.DB.Begin()
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM station_tariffs WHERE station_id=?`, stationID); err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, p := range periods {
		_, err = tx.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
			VALUES(?,?,?,?,?,?,1,?)`, stationID, p.Name, p.Start, p.End, p.PriceCentsPerKWh, p.ServiceCentsPerKWh, now())
		if err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (a *App) getStation(id, tenantID int64) (Station, error) {
	var st Station
	err := a.DB.QueryRow(`SELECT id,tenant_id,name,address,area_code,area_name,default_start_time,start_threshold_cents,stop_threshold_cents,
		warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,
		pre_auth_cents,max_overdraft_cents,contact_phone,business_hours,lng,lat,free_minutes,min_fee_cents,max_fee_cents,status
		FROM stations WHERE id=? AND tenant_id=?`, id, tenantID).
		Scan(&st.ID, &st.TenantID, &st.Name, &st.Address, &st.AreaCode, &st.AreaName, &st.DefaultStartTime, &st.StartThresholdCents,
			&st.StopThresholdCents, &st.WarnThresholdCents, &st.SettlementTimeoutHrs, &st.PriceCentsPerKWh, &st.ServiceFeeCentsPerKWh,
			&st.LossPercent, &st.TariffMode, &st.PreAuthCents, &st.MaxOverdraftCents,
			&st.ContactPhone, &st.BusinessHours, &st.Lng, &st.Lat,
			&st.FreeMinutes, &st.MinFeeCents, &st.MaxFeeCents, &st.Status)
	return st, err
}

func (a *App) listStations(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT st.id,st.tenant_id,st.name,st.address,st.area_code,st.area_name,st.default_start_time,st.start_threshold_cents,st.stop_threshold_cents,
		st.warn_threshold_cents,st.settlement_timeout_hours,st.price_cents_per_kwh,st.service_fee_cents_per_kwh,st.loss_percent,st.tariff_mode,
		st.pre_auth_cents,st.max_overdraft_cents,st.contact_phone,st.business_hours,st.lng,st.lat,
		st.free_minutes,st.min_fee_cents,st.max_fee_cents,st.status,COALESCE(t.name,'')
		FROM stations st LEFT JOIN tenants t ON t.id=st.tenant_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND st.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if clause, kargs := keywordClause(keyword, "st.name", "st.address", "st.area_name", "COALESCE(t.name,'')"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	query += ` ORDER BY st.id DESC`
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	stations := make([]Station, 0)
	tenantNames := make(map[int64]string)
	for rows.Next() {
		var st Station
		var tenantName string
		if err = rows.Scan(&st.ID, &st.TenantID, &st.Name, &st.Address, &st.AreaCode, &st.AreaName, &st.DefaultStartTime, &st.StartThresholdCents,
			&st.StopThresholdCents, &st.WarnThresholdCents, &st.SettlementTimeoutHrs, &st.PriceCentsPerKWh, &st.ServiceFeeCentsPerKWh,
			&st.LossPercent, &st.TariffMode, &st.PreAuthCents, &st.MaxOverdraftCents,
			&st.ContactPhone, &st.BusinessHours, &st.Lng, &st.Lat,
			&st.FreeMinutes, &st.MinFeeCents, &st.MaxFeeCents, &st.Status, &tenantName); err != nil {
			writeErr(w, err)
			return
		}
		stations = append(stations, st)
		tenantNames[st.ID] = tenantName
	}
	if err = rows.Err(); err != nil {
		writeErr(w, err)
		return
	}
	// DB 连接池仅 1 个连接：必须先关闭结果集再发起下一条查询，否则会死锁。
	rows.Close()

	// 一次性加载全部启用时段按场站分组，避免逐场站查询（N+1）。
	periodsByStation := make(map[int64][]TariffPeriod)
	prows, err := a.DB.Query(`SELECT station_id,id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh
		FROM station_tariffs WHERE enabled=1 ORDER BY id`)
	if err != nil {
		writeErr(w, err)
		return
	}
	for prows.Next() {
		var sid int64
		var p TariffPeriod
		if err = prows.Scan(&sid, &p.ID, &p.Name, &p.Start, &p.End, &p.PriceCentsPerKWh, &p.ServiceCentsPerKWh); err != nil {
			prows.Close()
			writeErr(w, err)
			return
		}
		periodsByStation[sid] = append(periodsByStation[sid], p)
	}
	prows.Close()

	// 枪数统计：H5 首页要在场站列表上直接显示「空闲 N/M」。
	// 早期列表接口不带枪数据，前端 fallback 恒为空数组 → 所有场站都显示「空闲 0/0」，
	// 用户误以为无枪可用。一次聚合查询避免 N+1（单连接池下尤其重要）。
	type gunCounts struct{ total, idle int64 }
	countsByStation := make(map[int64]gunCounts)
	grows, gerr := a.DB.Query(`SELECT p.station_id,COUNT(g.id),
		COALESCE(SUM(CASE WHEN g.status='idle' AND p.enabled=1 AND p.maintenance_status='normal' THEN 1 ELSE 0 END),0)
		FROM piles p LEFT JOIN guns g ON g.pile_id=p.id GROUP BY p.station_id`)
	if gerr == nil {
		for grows.Next() {
			var sid int64
			var c gunCounts
			if grows.Scan(&sid, &c.total, &c.idle) == nil {
				countsByStation[sid] = c
			}
		}
		grows.Close()
	}

	out := make([]map[string]any, 0)
	cnNow := time.Now().In(time.FixedZone("CST", 8*3600))
	for _, st := range stations {
		m := stationMap(st)
		m["tenantName"] = tenantNames[st.ID]
		if c, ok := countsByStation[st.ID]; ok {
			m["totalGuns"] = c.total
			m["availableGuns"] = c.idle
		} else {
			m["totalGuns"] = 0
			m["availableGuns"] = 0
		}
		// 分时场站额外返回当前时段实际执行的价格，便于列表直接展示。
		if st.TariffMode == "tou" {
			if p := periodAt(cnNow, periodsByStation[st.ID]); p != nil {
				m["currentPriceCentsPerKwh"] = p.PriceCentsPerKWh
				m["currentServiceFeeCentsPerKwh"] = p.ServiceCentsPerKWh
				m["currentPeriodName"] = p.Name
			}
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

func stationMap(st Station) map[string]any {
	return map[string]any{
		"id": st.ID, "tenantId": st.TenantID, "name": st.Name, "address": st.Address,
		"areaCode": st.AreaCode, "areaName": st.AreaName,
		"defaultStartTime": st.DefaultStartTime, "startThresholdCents": st.StartThresholdCents,
		"stopThresholdCents": st.StopThresholdCents, "warnThresholdCents": st.WarnThresholdCents,
		"settlementTimeoutHours": st.SettlementTimeoutHrs, "priceCentsPerKwh": st.PriceCentsPerKWh,
		"serviceFeeCentsPerKwh": st.ServiceFeeCentsPerKWh, "lossPercent": st.LossPercent, "tariffMode": st.TariffMode,
		"preAuthCents": st.PreAuthCents, "maxOverdraftCents": st.MaxOverdraftCents,
		"status": st.Status,
	}
}

func (a *App) createStation(w http.ResponseWriter, r *http.Request) {
	var req stationReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	normalizeStation(&req)
	if req.Name == "" {
		writeErr(w, fail(400, "场站名称不能为空"))
		return
	}
	// 新建场站：未指定状态时默认启用。
	if req.Status == "" {
		req.Status = "active"
	}
	if !stationStatuses[req.Status] {
		writeErr(w, fail(400, "场站状态取值非法"))
		return
	}
	tenantID, err := scopeTenant(r, req.TenantID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.TariffMode == "tou" {
		if err = validatePeriods(req.Periods); err != nil {
			writeErr(w, err)
			return
		}
	}
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	res, err := tx.Exec(`INSERT INTO stations(tenant_id,name,address,area_code,area_name,default_start_time,start_threshold_cents,
		stop_threshold_cents,warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,
		pre_auth_cents,max_overdraft_cents,contact_phone,business_hours,lng,lat,free_minutes,min_fee_cents,max_fee_cents,status,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, tenantID, req.Name, req.Address, req.AreaCode, req.AreaName, req.DefaultStartTime,
		req.StartThresholdCents, req.StopThresholdCents, req.WarnThresholdCents, req.SettlementTimeoutHrs,
		req.PriceCentsPerKWh, req.ServiceFeeCentsPerKWh, req.LossPercent, req.TariffMode,
		req.PreAuthCents, req.MaxOverdraftCents, req.ContactPhone, req.BusinessHours, req.Lng, req.Lat,
		req.FreeMinutes, req.MinFeeCents, req.MaxFeeCents, req.Status, now())
	if err != nil {
		_ = tx.Rollback()
		writeErr(w, err)
		return
	}
	id, _ := res.LastInsertId()
	if req.TariffMode == "tou" {
		if _, err = tx.Exec(`DELETE FROM station_tariffs WHERE station_id=?`, id); err != nil {
			_ = tx.Rollback()
			writeErr(w, err)
			return
		}
		for _, p := range req.Periods {
			if _, err = tx.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
				VALUES(?,?,?,?,?,?,1,?)`, id, p.Name, p.Start, p.End, p.PriceCentsPerKWh, p.ServiceCentsPerKWh, now()); err != nil {
				_ = tx.Rollback()
				writeErr(w, err)
				return
			}
		}
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	req.Name = ""
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (a *App) updateStation(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req stationReq
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	normalizeStation(&req)
	if req.TariffMode == "tou" {
		if err = validatePeriods(req.Periods); err != nil {
			writeErr(w, err)
			return
		}
	}
	// 状态取值校验 + 「未提交状态时保持原状」（P1-19）。
	//
	// 早期实现里 normalizeStation 会把空状态补成 "active"，
	// 于是「编辑场站」这个动作本身就把停用的场站救活了 ——
	// 运营停用一个场站后，有人顺手改了下地址，场站就重新接单了，
	// 而且界面上看不出任何异常。
	//
	// 现在：状态为空 → 不动数据库里的状态；状态非空 → 校验白名单后写入。
	if req.Status != "" && !stationStatuses[req.Status] {
		writeErr(w, fail(400, "场站状态取值非法"))
		return
	}
	statusArg := req.Status
	if statusArg == "" {
		statusArg = "-"
	}
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	if current(r).Role == "super" {
		_, err = tx.Exec(`UPDATE stations SET name=?,address=?,area_code=?,area_name=?,default_start_time=?,start_threshold_cents=?,
			stop_threshold_cents=?,warn_threshold_cents=?,settlement_timeout_hours=?,price_cents_per_kwh=?,service_fee_cents_per_kwh=?,loss_percent=?,tariff_mode=?,
			pre_auth_cents=?,max_overdraft_cents=?,contact_phone=?,business_hours=?,lng=?,lat=?,
			free_minutes=?,min_fee_cents=?,max_fee_cents=?,status=CASE WHEN ?='-' THEN status ELSE ? END
			WHERE id=?`, req.Name, req.Address, req.AreaCode, req.AreaName, req.DefaultStartTime, req.StartThresholdCents,
			req.StopThresholdCents, req.WarnThresholdCents, req.SettlementTimeoutHrs, req.PriceCentsPerKWh,
			req.ServiceFeeCentsPerKWh, req.LossPercent, req.TariffMode, req.PreAuthCents, req.MaxOverdraftCents,
			req.ContactPhone, req.BusinessHours, req.Lng, req.Lat,
			req.FreeMinutes, req.MinFeeCents, req.MaxFeeCents,
			statusArg, statusArg, id)
	} else {
		_, err = tx.Exec(`UPDATE stations SET name=?,address=?,area_code=?,area_name=?,default_start_time=?,start_threshold_cents=?,
			stop_threshold_cents=?,warn_threshold_cents=?,settlement_timeout_hours=?,price_cents_per_kwh=?,service_fee_cents_per_kwh=?,loss_percent=?,tariff_mode=?,
			pre_auth_cents=?,max_overdraft_cents=?,contact_phone=?,business_hours=?,lng=?,lat=?,
			free_minutes=?,min_fee_cents=?,max_fee_cents=?,status=CASE WHEN ?='-' THEN status ELSE ? END
			WHERE id=? AND tenant_id=?`, req.Name, req.Address, req.AreaCode, req.AreaName, req.DefaultStartTime, req.StartThresholdCents,
			req.StopThresholdCents, req.WarnThresholdCents, req.SettlementTimeoutHrs, req.PriceCentsPerKWh,
			req.ServiceFeeCentsPerKWh, req.LossPercent, req.TariffMode, req.PreAuthCents, req.MaxOverdraftCents,
			req.ContactPhone, req.BusinessHours, req.Lng, req.Lat,
			req.FreeMinutes, req.MinFeeCents, req.MaxFeeCents,
			statusArg, statusArg, id, current(r).TenantID)
	}
	if err != nil {
		_ = tx.Rollback()
		writeErr(w, err)
		return
	}
	// 非超管的 UPDATE 带 tenant_id 条件，但 SQLite 更新 0 行不报错；
	// 必须显式检查影响行数，否则可用他人站 id 走到下面的 DELETE/INSERT 越权改写资费。
	if current(r).Role != "super" {
		var owner int64
		if err = tx.QueryRow(`SELECT tenant_id FROM stations WHERE id=?`, id).Scan(&owner); err != nil || owner != current(r).TenantID {
			_ = tx.Rollback()
			writeErr(w, fail(404, "场站不存在"))
			return
		}
	}
	_, err = tx.Exec(`DELETE FROM station_tariffs WHERE station_id=?`, id)
	if err == nil && req.TariffMode == "tou" {
		for _, p := range req.Periods {
			if _, err = tx.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at)
				VALUES(?,?,?,?,?,?,1,?)`, id, p.Name, p.Start, p.End, p.PriceCentsPerKWh, p.ServiceCentsPerKWh, now()); err != nil {
				break
			}
		}
	}
	if err != nil {
		_ = tx.Rollback()
		writeErr(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	// 改价必须留痕：费率直接决定用户账单，事故后要能回答「谁在何时把电价改成了多少」。
	// 早期 auditTariff 常量定义了却没有任何调用点，改价事件只随请求日志丢失。
	a.auditRequest(r, auditTariff, "station:"+itoa64(id),
		"price="+itoa64(req.PriceCentsPerKWh)+" service="+itoa64(req.ServiceFeeCentsPerKWh)+
			" loss="+strconv.FormatFloat(req.LossPercent, 'f', 1, 64)+" mode="+req.TariffMode+
			" free="+itoa(req.FreeMinutes)+" min="+itoa64(req.MinFeeCents)+" max="+itoa64(req.MaxFeeCents))
	writeJSON(w, http.StatusOK, true)
}

type pileReq struct {
	TenantID      int64   `json:"tenantId"`
	StationID     int64   `json:"stationId"`
	DeviceNo      string  `json:"deviceNo"`
	GunCount      int     `json:"gunCount"`
	NotifyEnabled *bool   `json:"notifyEnabled"`
	RatedPowerKw  float64 `json:"ratedPowerKw"`
	// MaintenanceStatus 是人工标记的运维状态：normal / fault / maintenance。
	// 空串按 normal 处理。
	MaintenanceStatus string `json:"maintenanceStatus"`
}

func (a *App) listPiles(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT p.id,p.station_id,p.device_no,p.status,p.enabled,p.notify_enabled,p.last_seen_at,COALESCE(s.name,''),
		COALESCE(t.name,''),p.tenant_id,p.firmware_version,p.health,p.fault_count,p.fault_note,
		p.maintenance_status,p.rated_power_kw,
		(SELECT COUNT(*) FROM guns g WHERE g.pile_id=p.id) FROM piles p
		LEFT JOIN stations s ON s.id=p.station_id LEFT JOIN tenants t ON t.id=p.tenant_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND p.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if clause, kargs := keywordClause(keyword, "p.device_no", "COALESCE(s.name,'')", "COALESCE(t.name,'')"); clause != "" {
		query += clause
		args = append(args, kargs...)
	}
	// 分页：总数与当页数据分别查询，WHERE 条件保持一致。
	countQuery := `SELECT COUNT(*) FROM piles p
		LEFT JOIN stations s ON s.id=p.station_id LEFT JOIN tenants t ON t.id=p.tenant_id WHERE 1=1`
	countArgs := []any{}
	if s.Role != "super" {
		countQuery += ` AND p.tenant_id=?`
		countArgs = append(countArgs, s.TenantID)
	}
	if clause, kargs := keywordClause(keyword, "p.device_no", "COALESCE(s.name,'')", "COALESCE(t.name,'')"); clause != "" {
		countQuery += clause
		countArgs = append(countArgs, kargs...)
	}
	total := countRows(a.DB, countQuery, countArgs...)

	limit, offset := pageParams(r, 200, 1000)
	query += ` ORDER BY p.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, stationID, tenantID int64
		var deviceNo, status, lastSeen, stationName, tenantName, firmware, faultNote string
		var maintenance string
		var gunCount, health, faultCount int
		var ratedPower float64
		var notifyEnabled, enabled int
		if err = rows.Scan(&id, &stationID, &deviceNo, &status, &enabled, &notifyEnabled, &lastSeen, &stationName, &tenantName,
			&tenantID, &firmware, &health, &faultCount, &faultNote, &maintenance, &ratedPower, &gunCount); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "stationId": stationID, "deviceNo": deviceNo, "status": status,
			"enabled": enabled == 1, "notifyEnabled": notifyEnabled == 1, "lastSeenAt": lastSeen, "stationName": stationName,
			"tenantName": tenantName, "tenantId": tenantID, "gunCount": gunCount,
			"firmwareVersion": firmware, "health": health, "faultCount": faultCount, "faultNote": faultNote,
			"maintenanceStatus": maintenance, "maintenanceText": pileMaintenanceText[maintenance],
			"ratedPowerKw": ratedPower})
	}
	writePaged(w, total, limit, offset, out)
}

func (a *App) createPile(w http.ResponseWriter, r *http.Request) {
	var req pileReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.StationID <= 0 {
		writeErr(w, fail(400, "请选择场站"))
		return
	}
	if req.GunCount <= 0 {
		req.GunCount = 1
	}
	if req.GunCount > 32 {
		req.GunCount = 32
	}
	maintenance, err := normalizeMaintenanceStatus(req.MaintenanceStatus)
	if err != nil {
		writeErr(w, err)
		return
	}
	ratedPower, err := normalizeRatedPowerKw(req.RatedPowerKw)
	if err != nil {
		writeErr(w, err)
		return
	}
	deviceNo, gunCodes, err := a.createPileInternal(current(r), req.StationID, req.GunCount, req.DeviceNo, req.NotifyEnabled, ratedPower, maintenance)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deviceNo": deviceNo,
		"gunCount": req.GunCount, "gunCodes": gunCodes})
}

// pileDeviceStatuses 是 piles.status 的合法取值（设备连通状态）。
// 只有 pending / online / offline 三个值，且只允许由设备网关与离线巡检写入。
var pileDeviceStatuses = map[string]bool{
	"pending": true,
	"online":  true,
	"offline": true,
}

func (a *App) updatePile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		// Enabled 是运营启用开关（true=启用，false=停用）。
		// 与设备在线状态解耦：停用只影响是否接受新的充电启动，不影响设备上报心跳。
		Enabled *bool `json:"enabled"`
		// Status 是设备连通状态，运营侧不可直接写入。
		// 这里仅接受历史客户端可能传来的运营态取值并做映射，避免旧前端调用直接 400。
		Status        string `json:"status"`
		NotifyEnabled *bool  `json:"notifyEnabled"`
		// MaintenanceStatus 是人工标记的运维状态（normal/fault/maintenance）。
		// 与 Status 完全解耦：设备在线不代表桩能用。
		MaintenanceStatus *string `json:"maintenanceStatus"`
		// RatedPowerKw 是额定功率（kW），指针以区分「不修改」与「改成 0」。
		RatedPowerKw *float64 `json:"ratedPowerKw"`
	}
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)

	// 兼容旧前端：它们把 status 当运营态用（active/disabled），
	// 这里翻译成 enabled，不再写入设备连通状态。
	if req.Enabled == nil && req.Status != "" {
		switch {
		case req.Status == "active":
			req.Enabled = boolPtr(true)
		case req.Status == "disabled":
			req.Enabled = boolPtr(false)
		case pileDeviceStatuses[req.Status]:
			// 设备态：运营无权直接设置，交由心跳维护。这里直接忽略。
			req.Enabled = nil
		default:
			writeErr(w, fail(400, "非法的桩状态取值："+req.Status))
			return
		}
	}
	if req.Enabled == nil && req.NotifyEnabled == nil && req.MaintenanceStatus == nil && req.RatedPowerKw == nil {
		writeErr(w, fail(400, "没有需要更新的字段"))
		return
	}

	sqlTail := ``
	args := []any{}
	if req.Enabled != nil {
		sqlTail += ` SET enabled=?`
		flag := 0
		if *req.Enabled {
			flag = 1
		}
		args = append(args, flag)
	}
	if req.NotifyEnabled != nil {
		notifyArg := 0
		if *req.NotifyEnabled {
			notifyArg = 1
		}
		if sqlTail == "" {
			sqlTail = ` SET notify_enabled=?`
		} else {
			sqlTail += `,notify_enabled=?`
		}
		args = append(args, notifyArg)
	}
	if req.MaintenanceStatus != nil {
		maintenance, err := normalizeMaintenanceStatus(*req.MaintenanceStatus)
		if err != nil {
			writeErr(w, err)
			return
		}
		if sqlTail == "" {
			sqlTail = ` SET maintenance_status=?`
		} else {
			sqlTail += `,maintenance_status=?`
		}
		args = append(args, maintenance)
	}
	if req.RatedPowerKw != nil {
		rated, err := normalizeRatedPowerKw(*req.RatedPowerKw)
		if err != nil {
			writeErr(w, err)
			return
		}
		if sqlTail == "" {
			sqlTail = ` SET rated_power_kw=?`
		} else {
			sqlTail += `,rated_power_kw=?`
		}
		args = append(args, rated)
	}
	query := `UPDATE piles` + sqlTail + ` WHERE id=?`
	args = append(args, id)
	if s.Role != "super" {
		query += ` AND tenant_id=?`
		args = append(args, s.TenantID)
	}
	if _, err = a.DB.Exec(query, args...); err != nil {
		writeErr(w, err)
		return
	}
	if req.Enabled != nil {
		a.logf("pile %d enabled=%v by tenant=%d role=%s", id, *req.Enabled, s.TenantID, s.Role)
	}
	if req.MaintenanceStatus != nil {
		a.auditRequest(r, auditSettings, "piles", "id="+itoa64(id)+" maintenance="+*req.MaintenanceStatus)
	}
	writeJSON(w, http.StatusOK, true)
}

func boolPtr(b bool) *bool { return &b }

func (a *App) listGuns(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	stationID, _ := strconv.ParseInt(r.URL.Query().Get("stationId"), 10, 64)
	// 不返回 qr_token：二维码令牌仅运营端按需下载（/api/guns/{id}/qrcode），
	// 普通用户拿到 token 可自行构造扫码链接，放宽了访问边界。
	query := `SELECT g.id,g.pile_id,g.gun_no,g.gun_code,g.status,p.device_no,COALESCE(st.name,''),p.station_id,p.enabled,
		g.device_status,g.fault_code,g.last_report_at,p.maintenance_status,p.rated_power_kw,p.health,p.firmware_version
		FROM guns g JOIN piles p ON p.id=g.pile_id LEFT JOIN stations st ON st.id=p.station_id WHERE 1=1`
	args := []any{}
	if s.Role != "super" {
		query += ` AND g.tenant_id=?`
		args = append(args, s.TenantID)
	}
	if stationID > 0 {
		query += ` AND p.station_id=?`
		args = append(args, stationID)
	}
	countQuery := `SELECT COUNT(*) FROM guns g JOIN piles p ON p.id=g.pile_id
		LEFT JOIN stations st ON st.id=p.station_id WHERE 1=1`
	countArgs := []any{}
	if s.Role != "super" {
		countQuery += ` AND g.tenant_id=?`
		countArgs = append(countArgs, s.TenantID)
	}
	if stationID > 0 {
		countQuery += ` AND p.station_id=?`
		countArgs = append(countArgs, stationID)
	}
	total := countRows(a.DB, countQuery, countArgs...)

	limit, offset := pageParams(r, 500, 2000)
	query += ` ORDER BY p.id,g.gun_no LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, pileID, station int64
		var status, deviceNo, stationName, gunCode, deviceStatus, faultCode, lastReportAt string
		var maintenance, firmware string
		var gunNo, enabled, health int
		var ratedPower float64
		if err = rows.Scan(&id, &pileID, &gunNo, &gunCode, &status, &deviceNo, &stationName, &station, &enabled,
			&deviceStatus, &faultCode, &lastReportAt, &maintenance, &ratedPower, &health, &firmware); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "pileId": pileID, "gunNo": gunNo, "gunCode": gunCode,
			"status": status, "deviceNo": deviceNo, "stationName": stationName, "stationId": station,
			"pileEnabled":  enabled == 1,
			"deviceStatus": deviceStatus, "faultCode": faultCode, "lastReportAt": lastReportAt,
			"maintenanceStatus": maintenance, "maintenanceText": pileMaintenanceText[maintenance],
			"ratedPowerKw": ratedPower, "health": health, "firmwareVersion": firmware})
	}
	writePaged(w, total, limit, offset, out)
}

type gunInfo struct {
	ID        int64
	TenantID  int64
	GunNo     int
	GunCode   string
	Status    string
	DeviceNo  string
	StationID int64
	// PileEnabled 是所属桩的运营启用状态：false 表示该桩已停用，不能再启动新的充电。
	PileEnabled bool
	// PileStatus 是所属桩的设备连通状态：pending 未接入 / online 在线 / offline 离线。
	PileStatus string
	// PileMaintenance 是所属桩的人工标记运维状态：normal / fault / maintenance。
	// 故障与检修中的桩不接受新的充电启动。
	PileMaintenance string
}

func (a *App) getGun(id, tenantID int64) (gunInfo, error) {
	var g gunInfo
	err := a.DB.QueryRow(`SELECT g.id,g.tenant_id,g.gun_no,g.gun_code,g.status,p.device_no,p.station_id,p.enabled,p.status,p.maintenance_status FROM guns g
		JOIN piles p ON p.id=g.pile_id WHERE g.id=? AND g.tenant_id=?`, id, tenantID).
		Scan(&g.ID, &g.TenantID, &g.GunNo, &g.GunCode, &g.Status, &g.DeviceNo, &g.StationID, &g.PileEnabled, &g.PileStatus, &g.PileMaintenance)
	return g, err
}

// getGunForScope 按会话作用域读取充电枪。
//
// 超管可见全部租户的枪（超管 TenantID 恒为 0，按租户过滤必然查不到），
// 其余角色锁定本租户。
func (a *App) getGunForScope(id int64, s Session) (gunInfo, error) {
	if s.Role == "super" {
		return a.getGunAnyTenant(id)
	}
	return a.getGun(id, s.TenantID)
}

// getGunAnyTenant 不限租户读取充电枪（仅供超管使用）。
func (a *App) getGunAnyTenant(id int64) (gunInfo, error) {
	var g gunInfo
	err := a.DB.QueryRow(`SELECT g.id,g.tenant_id,g.gun_no,g.gun_code,g.status,p.device_no,p.station_id,p.enabled,p.status,p.maintenance_status FROM guns g
		JOIN piles p ON p.id=g.pile_id WHERE g.id=?`, id).
		Scan(&g.ID, &g.TenantID, &g.GunNo, &g.GunCode, &g.Status, &g.DeviceNo, &g.StationID, &g.PileEnabled, &g.PileStatus, &g.PileMaintenance)
	return g, err
}

// getStationTariffs 返回场站的分时段资费配置（含计费模式与默认单价），用于前端编辑回填。
func (a *App) getStationTariffs(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	s := current(r)
	var tenantID int64
	if s.Role == "super" {
		err = a.DB.QueryRow(`SELECT tenant_id FROM stations WHERE id=?`, id).Scan(&tenantID)
	} else {
		err = a.DB.QueryRow(`SELECT tenant_id FROM stations WHERE id=? AND tenant_id=?`, id, s.TenantID).Scan(&tenantID)
	}
	if err != nil {
		writeErr(w, fail(404, "场站不存在"))
		return
	}
	var price, svc int64
	var loss float64
	var mode string
	if err = a.DB.QueryRow(`SELECT price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode FROM stations WHERE id=?`, id).
		Scan(&price, &svc, &loss, &mode); err != nil {
		writeErr(w, err)
		return
	}
	periods, err := loadPeriods(a.DB, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := []map[string]any{}
	for _, p := range periods {
		out = append(out, map[string]any{
			"id": p.ID, "name": p.Name, "start": p.Start, "end": p.End,
			"priceCentsPerKwh": p.PriceCentsPerKWh, "serviceCentsPerKwh": p.ServiceCentsPerKWh,
		})
	}
	res := map[string]any{
		"tariffMode": mode, "priceCentsPerKwh": price, "serviceFeeCentsPerKwh": svc,
		"lossPercent": loss, "periods": out,
	}
	if mode == "tou" && len(periods) > 0 {
		cnNow := time.Now().In(time.FixedZone("CST", 8*3600))
		if p := periodAt(cnNow, periods); p != nil {
			res["currentPriceCentsPerKwh"] = p.PriceCentsPerKWh
			res["currentServiceFeeCentsPerKwh"] = p.ServiceCentsPerKWh
			res["currentPeriodName"] = p.Name
		}
	}
	writeJSON(w, http.StatusOK, res)
}
