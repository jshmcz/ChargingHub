package app

import (
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCSVFieldBlocksFormulaInjection 回归：CSV 公式注入必须被挡住，
// **包括带前导空白的载荷**。
//
// 早期实现只检查 s[0]，于是 " =cmd|'/C calc'!A0" 能绕过 ——
// Excel 打开时会自己去掉前导空格再当公式执行，
// 运营导出后随手点一下就可能在本机执行任意命令。
func TestCSVFieldBlocksFormulaInjection(t *testing.T) {
	dangerous := []string{
		"=1+1",
		"+1+1",
		"-1+1",
		"@SUM(A1)",
		"=cmd|'/C calc'!A0",
		" =cmd|'/C calc'!A0",
		"   =1+1",
		"\t=1+1",
		"  \t =1+1",
	}
	for _, s := range dangerous {
		got := csvField(s)
		if !strings.HasPrefix(got, "'") {
			t.Errorf("字段 %q 未被降级为文本，实际输出 %q", s, got)
		}
	}
	// 正常内容不能被误伤。
	for _, s := range []string{"张三", "13800000001", "场站A", "0.00", "2026-01-01 10:00:00", "a-b"} {
		if got := csvField(s); strings.HasPrefix(got, "'") {
			t.Errorf("字段 %q 被误加了前缀: %q", s, got)
		}
	}
	// 含逗号/引号的字段必须正确加引号。
	if got := csvField(`a,b`); got != `"a,b"` {
		t.Errorf("含逗号字段转义错误: %q", got)
	}
	if got := csvField(`他说"你好"`); got != `"他说""你好"""` {
		t.Errorf("含引号字段转义错误: %q", got)
	}
}

// TestExportTimeTextConvertsToLocalTime 导出时间必须是**本地时间**。
//
// 库里统一存 UTC，运营看的是本地时间。
// 直接导出 UTC 字符串会让一笔 11:37 的订单显示成 03:37，
// 运营会以为系统算错了时间。
func TestExportTimeTextConvertsToLocalTime(t *testing.T) {
	got := exportTimeText("2026-01-01T03:37:08Z")
	if !strings.Contains(got, "11:37:08") {
		t.Fatalf("导出时间未转成地时间: %q", got)
	}
	// 空值与无法解析的值必须原样返回，不能被静默改成空。
	if got := exportTimeText(""); got != "" {
		t.Fatalf("空时间应返回空串，实际 %q", got)
	}
	if got := exportTimeText("not-a-time"); got != "not-a-time" {
		t.Fatalf("非法时间应原样返回，实际 %q", got)
	}
}

// TestCSVWriterRespectsRowLimit 导出行数必须有上限，
// 否则一次「导出全年订单」就能把进程内存吃光。
func TestCSVWriterRespectsRowLimit(t *testing.T) {
	rr := httptest.NewRecorder()
	c := newCSVWriterLimit(rr, "t.csv", 3)
	for i := 0; i < 10; i++ {
		c.write("a", "b")
	}
	c.flush()
	if !c.truncated {
		t.Fatal("超出上限时必须标记 truncated")
	}
	lines := strings.Split(strings.TrimSpace(rr.Body.String()), "\n")
	// 这里没有表头，写了 3 行就应该是 3 行。
	if got := len(lines); got != 3 {
		t.Fatalf("应只写 3 行数据，实际 %d 行", got)
	}
}

// TestExportOrdersIncludesReconciliationColumns 订单导出必须带上
// 桩端金额与差额 —— 这是「桩屏金额与平台账单对不上」的对账依据。
func TestExportOrdersIncludesReconciliationColumns(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,notify_enabled,created_at)
		VALUES(1,1,1,'32068400000001','online',1,1,'2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,gun_code,qr_token,status,created_at)
		VALUES(1,1,1,1,'320684000000010001','tok','idle','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,start_at,
		energy_wh,amount_cents,pile_amount_cents,created_at)
		VALUES(1,1,1,1,1,'settled','2026-01-01T03:37:08Z',10000,1200,1150,'2026-01-01T03:37:08Z')`)

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/reports/export/orders", nil)
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1}))
	rr := httptest.NewRecorder()
	a.exportOrders(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	// BOM
	if !strings.HasPrefix(body, "\xEF\xBB\xBF") {
		t.Fatal("CSV 必须带 UTF-8 BOM，否则 Excel 打开中文是乱码")
	}
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\xEF\xBB\xBF"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) < 2 {
		t.Fatalf("应有表头 + 至少 1 行数据，实际 %d 行", len(records))
	}
	header := records[0]
	row := records[1]
	idx := func(name string) int {
		for i, h := range header {
			if h == name {
				return i
			}
		}
		t.Fatalf("表头缺少列 %q：%v", name, header)
		return -1
	}
	// 桩端金额与差额
	pileIdx := idx("桩端金额(元)")
	diffIdx := idx("与桩端差额(元)")
	if row[pileIdx] != "11.50" {
		t.Errorf("桩端金额 = %q，期望 11.50", row[pileIdx])
	}
	// 平台 12.00 - 桩端 11.50 = 0.50
	if row[diffIdx] != "0.50" {
		t.Errorf("差额 = %q，期望 0.50", row[diffIdx])
	}
	// 桩编号
	devIdx := idx("桩编号")
	if row[devIdx] != "32068400000001" {
		t.Errorf("桩编号 = %q", row[devIdx])
	}
	// 时间必须是本地时间
	startIdx := idx("开始时间")
	if !strings.Contains(row[startIdx], "11:37:08") {
		t.Errorf("开始时间未转成本地时间: %q", row[startIdx])
	}
}

// TestExportLedgersIncludesTenantID 流水导出必须带租户ID，
// 否则超管导出全租户流水后无法按租户拆账。
func TestExportLedgersIncludesTenantID(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO wallet_ledgers(id,tenant_id,wallet_id,tenant_user_id,kind,amount_cents,balance_after,
		biz_no,created_at) VALUES(1,7,1,1,'recharge',5000,5000,'RC-1','2026-01-01T03:37:08Z')`)

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/reports/export/ledgers", nil)
	req = req.WithContext(contextWith(req, Session{Role: "super"}))
	rr := httptest.NewRecorder()
	a.exportLedgers(rr, req)
	body := rr.Body.String()
	records, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(body, "\xEF\xBB\xBF"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) < 2 {
		t.Fatalf("应有表头 + 至少 1 行数据，实际 %d 行", len(records))
	}
	header := records[0]
	row := records[1]
	found := false
	for i, h := range header {
		if h == "租户ID" {
			found = true
			if row[i] != "7" {
				t.Errorf("租户ID = %q，期望 7", row[i])
			}
		}
	}
	if !found {
		t.Fatalf("流水导出表头缺少「租户ID」列: %v", header)
	}
	// 时间必须是本地时间
	for i, h := range header {
		if h == "时间" {
			if !strings.Contains(row[i], "11:37:08") {
				t.Errorf("流水时间未转成本地时间: %q", row[i])
			}
		}
	}
}
