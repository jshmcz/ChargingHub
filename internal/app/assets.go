package app

import (
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type Station struct {
	ID                   int64
	TenantID             int64
	Name                 string
	Address              string
	AreaCode             string
	AreaName             string
	DefaultStartTime     string
	StartThresholdCents  int64
	StopThresholdCents   int64
	WarnThresholdCents   int64
	SettlementTimeoutHrs int64
	PriceCentsPerKWh     int64
	ServiceFeeCentsPerKWh int64
	LossPercent          float64
	TariffMode           string
	Status               string
}

type tariffPeriodReq struct {
	Name                 string `json:"name"`
	Start                string `json:"start"`
	End                  string `json:"end"`
	PriceCentsPerKWh     int64  `json:"priceCentsPerKwh"`
	ServiceCentsPerKWh   int64  `json:"serviceCentsPerKwh"`
}

type stationReq struct {
	TenantID             int64  `json:"tenantId"`
	Name                 string `json:"name"`
	Address              string `json:"address"`
	AreaCode             string `json:"areaCode"`
	AreaName             string `json:"areaName"`
	DefaultStartTime     string `json:"defaultStartTime"`
	StartThresholdCents  int64  `json:"startThresholdCents"`
	StopThresholdCents   int64  `json:"stopThresholdCents"`
	WarnThresholdCents   int64  `json:"warnThresholdCents"`
	SettlementTimeoutHrs int64  `json:"settlementTimeoutHours"`
	PriceCentsPerKWh      int64   `json:"priceCentsPerKwh"`
	ServiceFeeCentsPerKWh int64   `json:"serviceFeeCentsPerKwh"`
	LossPercent           float64 `json:"lossPercent"`
	TariffMode            string  `json:"tariffMode"`
	Periods              []tariffPeriodReq `json:"periods"`
	Status               string `json:"status"`
}

func normalizeStation(req *stationReq) {
	req.Name = strings.TrimSpace(req.Name)
	if req.DefaultStartTime == "" {
		req.DefaultStartTime = "22:00"
	}
	if req.StartThresholdCents <= 0 {
		req.StartThresholdCents = 5000
	}
	if req.StopThresholdCents <= 0 {
		req.StopThresholdCents = 2000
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
	if req.TariffMode != "tou" {
		req.TariffMode = "flat"
	}
	if req.ServiceFeeCentsPerKWh < 0 {
		req.ServiceFeeCentsPerKWh = 0
	}
	if req.LossPercent < 0 {
		req.LossPercent = 0
	}
	if req.LossPercent > 100 {
		req.LossPercent = 100
	}
	if req.Status == "" {
		req.Status = "active"
	}
}

// validatePeriods 校验分时段配置：时段合法且必须覆盖全天 24 分钟（无缝隙、无重叠）。
func validatePeriods(periods []tariffPeriodReq) error {
	if len(periods) == 0 {
		return fail(400, "分时模式必须配置至少一个时段")
	}
	// 用 1440 个布尔位标记覆盖情况。
	covered := make([]bool, 1440)
	for _, p := range periods {
		start, end := parseHHMM(p.Start), endBound(p.End)
		if start < 0 || parseHHMM(p.End) < 0 {
			return fail(400, "时段时间格式必须为 HH:MM（结束可为 24:00）")
		}
		if start >= 1440 {
			return fail(400, "时段开始时间不能为 24:00")
		}
		if p.PriceCentsPerKWh <= 0 {
			return fail(400, "时段电价必须大于 0")
		}
		if p.ServiceCentsPerKWh < 0 {
			return fail(400, "服务费不能为负数")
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
		warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,status FROM stations WHERE id=? AND tenant_id=?`, id, tenantID).
		Scan(&st.ID, &st.TenantID, &st.Name, &st.Address, &st.AreaCode, &st.AreaName, &st.DefaultStartTime, &st.StartThresholdCents,
			&st.StopThresholdCents, &st.WarnThresholdCents, &st.SettlementTimeoutHrs, &st.PriceCentsPerKWh, &st.ServiceFeeCentsPerKWh, &st.LossPercent, &st.TariffMode, &st.Status)
	return st, err
}

func (a *App) listStations(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT st.id,st.tenant_id,st.name,st.address,st.area_code,st.area_name,st.default_start_time,st.start_threshold_cents,st.stop_threshold_cents,
		st.warn_threshold_cents,st.settlement_timeout_hours,st.price_cents_per_kwh,st.service_fee_cents_per_kwh,st.loss_percent,st.tariff_mode,st.status,COALESCE(t.name,'')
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
			&st.StopThresholdCents, &st.WarnThresholdCents, &st.SettlementTimeoutHrs, &st.PriceCentsPerKWh, &st.ServiceFeeCentsPerKWh, &st.LossPercent, &st.TariffMode, &st.Status, &tenantName); err != nil {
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

	out := make([]map[string]any, 0)
	cnNow := time.Now().In(time.FixedZone("CST", 8*3600))
	for _, st := range stations {
		m := stationMap(st)
		m["tenantName"] = tenantNames[st.ID]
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
		stop_threshold_cents,warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent,tariff_mode,status,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, tenantID, req.Name, req.Address, req.AreaCode, req.AreaName, req.DefaultStartTime,
		req.StartThresholdCents, req.StopThresholdCents, req.WarnThresholdCents, req.SettlementTimeoutHrs,
		req.PriceCentsPerKWh, req.ServiceFeeCentsPerKWh, req.LossPercent, req.TariffMode, req.Status, now())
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
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	if current(r).Role == "super" {
		_, err = tx.Exec(`UPDATE stations SET name=?,address=?,area_code=?,area_name=?,default_start_time=?,start_threshold_cents=?,
			stop_threshold_cents=?,warn_threshold_cents=?,settlement_timeout_hours=?,price_cents_per_kwh=?,service_fee_cents_per_kwh=?,loss_percent=?,tariff_mode=?,status=?
			WHERE id=?`, req.Name, req.Address, req.AreaCode, req.AreaName, req.DefaultStartTime, req.StartThresholdCents,
			req.StopThresholdCents, req.WarnThresholdCents, req.SettlementTimeoutHrs, req.PriceCentsPerKWh,
			req.ServiceFeeCentsPerKWh, req.LossPercent, req.TariffMode, req.Status, id)
	} else {
		_, err = tx.Exec(`UPDATE stations SET name=?,address=?,area_code=?,area_name=?,default_start_time=?,start_threshold_cents=?,
			stop_threshold_cents=?,warn_threshold_cents=?,settlement_timeout_hours=?,price_cents_per_kwh=?,service_fee_cents_per_kwh=?,loss_percent=?,tariff_mode=?,status=?
			WHERE id=? AND tenant_id=?`, req.Name, req.Address, req.AreaCode, req.AreaName, req.DefaultStartTime, req.StartThresholdCents,
			req.StopThresholdCents, req.WarnThresholdCents, req.SettlementTimeoutHrs, req.PriceCentsPerKWh,
			req.ServiceFeeCentsPerKWh, req.LossPercent, req.TariffMode, req.Status, id, current(r).TenantID)
	}
	if err != nil {
		_ = tx.Rollback()
		writeErr(w, err)
		return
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
	writeJSON(w, http.StatusOK, true)
}

type pileReq struct {
	TenantID      int64  `json:"tenantId"`
	StationID     int64  `json:"stationId"`
	DeviceNo      string `json:"deviceNo"`
	GunCount      int    `json:"gunCount"`
	NotifyEnabled *bool  `json:"notifyEnabled"`
}

func (a *App) listPiles(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	keyword := r.URL.Query().Get("keyword")
	query := `SELECT p.id,p.station_id,p.device_no,p.status,p.notify_enabled,p.last_seen_at,COALESCE(s.name,''),
		COALESCE(t.name,''),p.tenant_id,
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
	query += ` ORDER BY p.id DESC`
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, stationID, tenantID int64
		var deviceNo, status, lastSeen, stationName, tenantName string
		var gunCount int
		var notifyEnabled int
		if err = rows.Scan(&id, &stationID, &deviceNo, &status, &notifyEnabled, &lastSeen, &stationName, &tenantName, &tenantID, &gunCount); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "stationId": stationID, "deviceNo": deviceNo, "status": status,
			"notifyEnabled": notifyEnabled == 1, "lastSeenAt": lastSeen, "stationName": stationName,
			"tenantName": tenantName, "tenantId": tenantID, "gunCount": gunCount})
	}
	writeJSON(w, http.StatusOK, out)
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
	// 桩必须归属其场站所在租户：普通角色锁定本租户，超管从场站反推租户。
	tenantID := current(r).TenantID
	st, err := a.getStation(req.StationID, tenantID)
	if err != nil && current(r).Role == "super" {
		// 超管可跨租户，按场站 ID 直接查其归属租户。
		err = a.DB.QueryRow(`SELECT id,tenant_id,name,address,area_code,area_name,default_start_time,start_threshold_cents,stop_threshold_cents,
			warn_threshold_cents,settlement_timeout_hours,price_cents_per_kwh,status FROM stations WHERE id=?`, req.StationID).
			Scan(&st.ID, &st.TenantID, &st.Name, &st.Address, &st.AreaCode, &st.AreaName, &st.DefaultStartTime, &st.StartThresholdCents,
				&st.StopThresholdCents, &st.WarnThresholdCents, &st.SettlementTimeoutHrs, &st.PriceCentsPerKWh, &st.Status)
		if err == nil {
			tenantID = st.TenantID
		}
	}
	if err != nil {
		writeErr(w, fail(404, "场站不存在"))
		return
	}
	if req.GunCount <= 0 {
		req.GunCount = 1
	}
	if req.GunCount > 32 {
		req.GunCount = 32
	}
	// 桩编号按场站区划码 + 全局流水生成 16 位，忽略前端传入的设备编号。
	a.mu.Lock()
	seq, err := a.nextPileSeq()
	a.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}
	req.DeviceNo = makePileNo(st.AreaCode, seq)
	secret := randomHex(16)
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	notifyFlag := 1 // 未显式传入时默认开启，兼容旧客户端
	if req.NotifyEnabled != nil && !*req.NotifyEnabled {
		notifyFlag = 0
	}
	res, err := tx.Exec(`INSERT INTO piles(tenant_id,station_id,device_no,secret,status,notify_enabled,created_at) VALUES(?,?,?,?,?,?,?)`,
		tenantID, req.StationID, req.DeviceNo, secret, "pending", notifyFlag, now())
	if err != nil {
		tx.Rollback()
		writeErr(w, err)
		return
	}
	pileID, _ := res.LastInsertId()
	gunCodes := make([]string, 0, req.GunCount)
	qrTokens := make([]string, 0, req.GunCount)
	for i := 1; i <= req.GunCount; i++ {
		code := makeGunCode(req.DeviceNo, i)
		token := randomHex(8)
		if _, err = tx.Exec(`INSERT INTO guns(tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at) VALUES(?,?,?,?,?,?,?)`,
			tenantID, pileID, i, code, token, "idle", now()); err != nil {
			tx.Rollback()
			writeErr(w, err)
			return
		}
		gunCodes = append(gunCodes, code)
		qrTokens = append(qrTokens, token)
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": pileID, "deviceNo": req.DeviceNo, "secret": secret,
		"gunCount": req.GunCount, "gunCodes": gunCodes, "qrTokens": qrTokens})
}

func (a *App) updatePile(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Status        string `json:"status"`
		NotifyEnabled *bool  `json:"notifyEnabled"`
	}
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Status == "" {
		req.Status = "active"
	}
	s := current(r)
	var notifyArg any
	sqlTail := ` SET status=?`
	args := []any{req.Status}
	if req.NotifyEnabled != nil {
		if *req.NotifyEnabled {
			notifyArg = 1
		} else {
			notifyArg = 0
		}
		sqlTail += `,notify_enabled=?`
		args = append(args, notifyArg)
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
	writeJSON(w, http.StatusOK, true)
}

func (a *App) regenerateSecret(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	secret := randomHex(16)
	var res sql.Result
	if current(r).Role == "super" {
		res, err = a.DB.Exec(`UPDATE piles SET secret=? WHERE id=?`, secret, id)
	} else {
		res, err = a.DB.Exec(`UPDATE piles SET secret=? WHERE id=? AND tenant_id=?`, secret, id, current(r).TenantID)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		writeErr(w, fail(404, "桩不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secret": secret})
}

func (a *App) listGuns(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	stationID, _ := strconv.ParseInt(r.URL.Query().Get("stationId"), 10, 64)
	query := `SELECT g.id,g.pile_id,g.gun_no,g.gun_code,g.qr_token,g.status,p.device_no,COALESCE(st.name,''),p.station_id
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
	query += ` ORDER BY p.id,g.gun_no`
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, pileID, station int64
		var status, deviceNo, stationName, gunCode, qrToken string
		var gunNo int
		if err = rows.Scan(&id, &pileID, &gunNo, &gunCode, &qrToken, &status, &deviceNo, &stationName, &station); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "pileId": pileID, "gunNo": gunNo, "gunCode": gunCode,
			"qrToken": qrToken, "status": status, "deviceNo": deviceNo, "stationName": stationName, "stationId": station})
	}
	writeJSON(w, http.StatusOK, out)
}

type gunInfo struct {
	ID        int64
	TenantID  int64
	GunNo     int
	GunCode   string
	Status    string
	DeviceNo  string
	StationID int64
}

func (a *App) getGun(id, tenantID int64) (gunInfo, error) {
	var g gunInfo
	err := a.DB.QueryRow(`SELECT g.id,g.tenant_id,g.gun_no,g.gun_code,g.status,p.device_no,p.station_id FROM guns g
		JOIN piles p ON p.id=g.pile_id WHERE g.id=? AND g.tenant_id=?`, id, tenantID).
		Scan(&g.ID, &g.TenantID, &g.GunNo, &g.GunCode, &g.Status, &g.DeviceNo, &g.StationID)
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
