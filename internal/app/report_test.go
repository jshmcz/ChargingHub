package app

import (
	"encoding/json"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestDashboardStatsNotCappedByListLimit 回归：看板指标必须来自 SQL 聚合，
// 不能受列表接口 LIMIT 500 的影响 —— 早期「订单总数」最大只能是 500。
func TestDashboardStatsNotCappedByListLimit(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	// 造 600 笔已结算订单
	for i := 1; i <= 600; i++ {
		seedOrder(t, db, int64(i), 1, 1, 1, 1, 1000, "settled")
	}
	// start_at 必须落在「今天」而不是写死日期：看板的 today 指标按本地时区
	// 的当日零点起算，写死日期的测试一过零点就会失败（today orders=0）。
	loc := time.FixedZone("CST", 8*3600)
	now := time.Now().In(loc)
	todayNoon := clock.Format2(time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, loc))
	_, _ = db.Exec(`UPDATE orders SET amount_cents=100,energy_wh=1000,start_at=? WHERE id<=600`,
		todayNoon)

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/dashboard/stats", nil)
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.dashboardStats(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	// 接口统一包装成 {"code":0,"data":{...},"message":"ok"}
	var out struct {
		Data struct {
			Today struct {
				Orders       int64 `json:"orders"`
				RevenueCents int64 `json:"revenueCents"`
				EnergyWh     int64 `json:"energyWh"`
			} `json:"today"`
			Total struct {
				Orders int64 `json:"orders"`
			} `json:"total"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Total.Orders != 600 {
		t.Fatalf("total orders=%d want 600 (must not be capped by LIST LIMIT 500)", out.Data.Total.Orders)
	}
	if out.Data.Today.Orders != 600 {
		t.Fatalf("today orders=%d want 600", out.Data.Today.Orders)
	}
	if out.Data.Today.RevenueCents != 60000 {
		t.Fatalf("today revenue=%d want 60000", out.Data.Today.RevenueCents)
	}
	if out.Data.Today.EnergyWh != 600000 {
		t.Fatalf("today energy=%d want 600000", out.Data.Today.EnergyWh)
	}
	t.Log("dashboard stats are aggregated, not capped OK")
}

// TestReconciliationDetectsBalanceMismatch 回归：对账报表必须算出
// 「流水推导余额」与「实际余额」的差额，差额非 0 即为账实不符。
func TestReconciliationDetectsBalanceMismatch(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	// 充值 10000（流水 +10000），余额也是 10000 → 差额应为 0
	_, _ = db.Exec(`INSERT INTO wallet_ledgers(tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		method,voucher_no,remark,operator_id,biz_no,created_at)
		VALUES(1,1,1,'recharge',10000,10000,'cash','','',0,'RC-1','2026-12-08T10:00:00Z')`)

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/reports/reconciliation", nil)
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.reconciliationReport(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out struct {
		Data struct {
			Rows []struct {
				DiffCents int64 `json:"diffCents"`
			} `json:"rows"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.Rows) != 1 {
		t.Fatalf("rows=%d want 1", len(out.Data.Rows))
	}
	if out.Data.Rows[0].DiffCents != 0 {
		t.Fatalf("diff=%d want 0 (balance must equal sum of ledgers)", out.Data.Rows[0].DiffCents)
	}

	// 人为把余额改坏（绕过流水），差额必须被算出来
	_, _ = db.Exec(`UPDATE wallets SET balance_cents=9999 WHERE id=1`)
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/api/reports/reconciliation", nil)
	req2 = req2.WithContext(contextWith(req2, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	a.reconciliationReport(rr2, req2)
	out.Data.Rows = nil
	if err := json.Unmarshal(rr2.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Rows[0].DiffCents == 0 {
		t.Fatalf("diff=0 but balance was tampered to 9999 (reconciliation must detect it)")
	}
	t.Log("reconciliation detects tampered balance OK")
}

// TestExportOrdersCSV 回归：订单导出必须是合法 CSV，带 UTF-8 BOM，
// 且字段里的逗号/引号被正确转义。
func TestExportOrdersCSV(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	seedOrder(t, db, 51, 1, 1, 1, 1, 1000, "settled")
	_, _ = db.Exec(`UPDATE orders SET amount_cents=100,energy_wh=1000,start_at='2026-12-08T10:00:00Z' WHERE id=51`)
	// 造一个带逗号和引号的场站名，验证转义
	_, _ = db.Exec(`UPDATE stations SET name='测试,场站"一"' WHERE id=1`)

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/orders/export", nil)
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.exportOrders(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	body := rr.Body.Bytes()
	if len(body) < 3 || body[0] != 0xEF || body[1] != 0xBB || body[2] != 0xBF {
		t.Fatalf("CSV must start with UTF-8 BOM, got %v", body[:min(3, len(body))])
	}
	ct := rr.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/csv") {
		t.Fatalf("content-type=%q want text/csv", ct)
	}
	if cd := rr.Header().Get("Content-Disposition"); !strings.Contains(cd, "attachment") {
		t.Fatalf("content-disposition=%q want attachment", cd)
	}
	text := string(body[3:])
	if !strings.Contains(text, `"测试,场站""一"""`) {
		t.Fatalf("CSV escaping wrong, got:\n%s", text)
	}
	// 表头 + 1 行数据
	lines := strings.Split(strings.TrimSpace(text), "\r\n")
	if len(lines) != 2 {
		t.Fatalf("lines=%d want 2 (header + 1 row):\n%s", len(lines), text)
	}
	t.Log("orders CSV export OK")
}

// TestCSVFieldPreventsFormulaInjection 回归：Excel 会把以 = + - @ 开头的单元格当公式执行，
// 导出的字段必须做防护。
func TestCSVFieldPreventsFormulaInjection(t *testing.T) {
	cases := map[string]string{
		"=1+1":     "'=1+1",
		"@SUM(A1)": "'@SUM(A1)",
		"+cmd":     "'+cmd",
		"-cmd":     "'-cmd",
		"正常文本":     "正常文本",
		"a,b":      `"a,b"`,
		`say "hi"`: `"say ""hi"""`,
	}
	for in, want := range cases {
		if got := csvField(in); got != want {
			t.Fatalf("csvField(%q)=%q want %q", in, got, want)
		}
	}
	t.Log("CSV formula injection guard OK")
}

// TestOrdersReportGroupsByDay 回归：订单报表按天聚合，且受日期区间过滤。
func TestOrdersReportGroupsByDay(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	seedOrder(t, db, 61, 1, 1, 1, 1, 1000, "settled")
	_, _ = db.Exec(`UPDATE orders SET amount_cents=100,energy_wh=1000,start_at='2026-12-08T10:00:00Z' WHERE id=61`)
	seedOrder(t, db, 62, 1, 1, 1, 1, 2000, "settled")
	_, _ = db.Exec(`UPDATE orders SET amount_cents=200,energy_wh=2000,start_at='2026-11-01T10:00:00Z' WHERE id=62`)

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/reports/orders?groupBy=day&from=2026-12-01&to=2026-12-31", nil)
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1, UserID: 1}))
	rr := httptest.NewRecorder()
	a.ordersReport(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out struct {
		Data struct {
			Rows []struct {
				Key         string `json:"key"`
				Orders      int64  `json:"orders"`
				AmountCents int64  `json:"amountCents"`
			} `json:"rows"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.Rows) != 1 {
		t.Fatalf("rows=%d want 1 (date filter must exclude 2026-11-01): %+v", len(out.Data.Rows), out.Data.Rows)
	}
	if out.Data.Rows[0].Key != "2026-12-08" || out.Data.Rows[0].Orders != 1 || out.Data.Rows[0].AmountCents != 100 {
		t.Fatalf("unexpected row: %+v", out.Data.Rows[0])
	}
	t.Log("orders report grouping OK")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
