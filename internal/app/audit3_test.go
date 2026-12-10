package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/clock"
)

// 断电阈值强制下限 20 元：低于下限的场站配置一律抬到 2000 分。
// 场站若能把阈值配成 0/1 分，实时扣减会在余额还有几分钱时才断电，
// 等于给「免费充电」开了窗口。
func TestStopThresholdFloorOnNormalize(t *testing.T) {
	for _, c := range []struct{ in, want int64 }{
		{-1, 2000}, {0, 2000}, {1, 2000}, {1999, 2000}, {2000, 2000}, {5000, 5000},
	} {
		req := &stationReq{StopThresholdCents: c.in}
		normalizeStation(req)
		if req.StopThresholdCents != c.want {
			t.Fatalf("stopThresholdCents in=%d got=%d want=%d", c.in, req.StopThresholdCents, c.want)
		}
	}
}

// 调度器必须对存量脏数据兜底：旧库里可能已经存着阈值=100 的场站，
// 只在写入侧校验挡不住它们。余额 1500 分 > 100 但 < 2000，必须断电。
func TestSchedulerEnforcesStopThresholdFloor(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	// 启动门槛与预扣清零，让余额 1500 能开单；断电阈值故意留非法的 100 分。
	if _, err := e.db.Exec(`UPDATE stations SET start_threshold_cents=0,pre_auth_cents=0,
		stop_threshold_cents=100,warn_threshold_cents=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	e.seedBalance(1500)
	if code, d := e.startCharge(e.gunID); code != http.StatusOK {
		t.Fatalf("startCharge status=%d body=%v", code, d)
	}
	orderID := e.lastOrderID()
	e.app.schedulerTick()
	if got := e.orderStatus(orderID); got != "pending_settle" {
		t.Fatalf("存量阈值 100 未被兜底到 2000，订单状态=%s", got)
	}
	e.assertAllInvariants("阈值下限兜底")
}

// 结算允许负余额后，审计必须显式标记，否则运营在审计表里
// 只看得到 amount/delta，无法一眼识别哪些单产生了欠款。
func TestSettleAuditMarksNegativeBalance(t *testing.T) {
	e := newScenarioEnv(t)
	defer e.db.Close()
	e.seedBalance(4000)
	if code, d := e.startCharge(e.gunID); code != http.StatusOK {
		t.Fatalf("startCharge status=%d body=%v", code, d)
	}
	orderID := e.lastOrderID()
	e.seedBalance(100)
	_, _ = e.db.Exec(`UPDATE orders SET status='pending_settle',energy_final=1,end_at=?,energy_wh=100000 WHERE id=?`,
		clock.NowString(), orderID)
	if err := e.app.settleOrder(orderID); err != nil {
		t.Fatal(err)
	}
	var detail string
	if err := e.db.QueryRow(`SELECT detail FROM audit_logs WHERE action='order_settle' ORDER BY id DESC LIMIT 1`).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, "NEGATIVE_BALANCE") || !strings.Contains(detail, "debtCents=11900") {
		t.Fatalf("结算审计未标记负余额: %s", detail)
	}
}

// order_anomalies 需要两个能力：
//  1. 同一次差异重复上报不刷表（唯一约束）；
//  2. 运营能在后台查到（查询接口 + 租户隔离）。
func TestOrderAnomaliesDedupAndScopedQuery(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	_, err := db.Exec(`CREATE TABLE order_anomalies(id INTEGER PRIMARY KEY AUTOINCREMENT,
		order_id INTEGER NOT NULL,device_no TEXT NOT NULL DEFAULT '',reason TEXT NOT NULL DEFAULT '',
		reported_wh INTEGER NOT NULL DEFAULT 0,booked_wh INTEGER NOT NULL DEFAULT 0,created_at TEXT NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_anomaly_dedup
		ON order_anomalies(order_id,device_no,reason,reported_wh,booked_wh)`)
	if err != nil {
		t.Fatal(err)
	}
	// 两笔订单：租户 1 与租户 2。
	_, _ = db.Exec(`INSERT INTO tenants(id,name) VALUES(2,'租户2')`)
	seedOrder(t, db, 1, 1, 1, 1, 1, 10000, "settled")
	seedOrder(t, db, 2, 2, 2, 1, 1, 10000, "settled")

	stmt := `INSERT OR IGNORE INTO order_anomalies(order_id,device_no,reason,reported_wh,booked_wh,created_at)
		VALUES(?,?,?,?,?,'2026-12-10T00:00:00Z')`
	// 同一差异重复上报 3 次（桩端重传）→ 只应留 1 条。
	for i := 0; i < 3; i++ {
		_, _ = db.Exec(stmt, 1, "DEV1", "settled_order_energy_mismatch", 5000, 10000)
	}
	// 另一笔不同的差异 → 应另留 1 条。
	_, _ = db.Exec(stmt, 1, "DEV1", "settled_order_energy_mismatch", 6000, 10000)
	// 跨租户的异常，租户 1 不得看到。
	_, _ = db.Exec(stmt, 2, "DEV2", "settled_order_energy_mismatch", 7000, 10000)

	var n int
	_ = db.QueryRow(`SELECT count(*) FROM order_anomalies WHERE order_id=1`).Scan(&n)
	if n != 2 {
		t.Fatalf("重复上报未去重：order_id=1 有 %d 条 want 2", n)
	}

	a := &App{DB: db}
	req := httptest.NewRequest(http.MethodGet, "/api/anomalies", nil)
	req = req.WithContext(contextWith(req, Session{Role: "tenant_admin", TenantID: 1}))
	rr := httptest.NewRecorder()
	a.listAnomalies(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("listAnomalies status=%d body=%s", rr.Code, rr.Body.String())
	}
	var env struct {
		Data []struct {
			OrderID int64 `json:"orderId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatal(err, rr.Body.String())
	}
	rows := env.Data
	if len(rows) != 2 {
		t.Fatalf("租户 1 应看到 2 条异常，实际 %d 条：%s", len(rows), rr.Body.String())
	}
	for _, row := range rows {
		if row.OrderID != 1 {
			t.Fatalf("越权看到其他租户的异常：orderId=%d", row.OrderID)
		}
	}
}
