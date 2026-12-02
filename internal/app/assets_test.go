package app

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

// 回归测试：DB 连接池仅 1 个连接，listStations 若在结果集未关闭时
// 再次查询 station_tariffs 会死锁，导致整个 HTTP 服务卡住。
func TestListStationsNoDeadlock(t *testing.T) {
	db := newTariffTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO tenants(id,name) VALUES(1,'租户A')`)
	_, _ = db.Exec(`INSERT INTO stations(id,tenant_id,name,address,tariff_mode,loss_percent,price_cents_per_kwh,service_fee_cents_per_kwh,created_at) VALUES
		(1,1,'单一站','','flat',5,150,0,'2026-01-01T00:00:00Z'),
		(2,1,'分时站','','tou',3,150,0,'2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO station_tariffs(station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled,created_at) VALUES
		(2,'平','00:00','23:59',120,10,1,'2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	req := httptest.NewRequest("GET", "/api/stations", nil)
	req = req.WithContext(contextWith(req, Session{Role: "super"}))
	rr := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		a.listStations(rr, req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("listStations deadlocked with single-connection pool")
	}

	var resp struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err, rr.Body.String())
	}
	out := resp.Data
	if len(out) != 2 {
		t.Fatalf("want 2 stations, got %d", len(out))
	}
	for _, m := range out {
		if m["id"] == float64(2) {
			if m["lossPercent"] != float64(3) {
				t.Errorf("lossPercent wrong: %v", m["lossPercent"])
			}
			if m["currentPriceCentsPerKwh"] != float64(120) {
				t.Errorf("currentPriceCentsPerKwh wrong: %v", m["currentPriceCentsPerKwh"])
			}
			return
		}
	}
	t.Fatal("station 2 not found")
}
