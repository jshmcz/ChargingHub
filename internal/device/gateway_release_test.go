package device

import (
	"github.com/jshmcz/ChargingHub/internal/clock"
	"testing"
	"time"
)

// TestTransactionReleasesGun 回归：0x3B（桩端上报充电结束）必须同时收口枪与预约单。
//
// 早期实现只更新了订单，枪一直停在「充电中」。业务侧的 gunBusy 按
// 「该枪有 charging 订单」判忙 —— 订单已结束、枪却永远显示占用，
// 这把枪再也预约不了、也启动不了（停止接口会因找不到 charging 订单而 404）。
func TestTransactionReleasesGun(t *testing.T) {
	dc, db, nextReply := newTestPeer(t, "32068400000001")
	if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no) VALUES(1,1,'charging',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'')`); err != nil {
		t.Fatal(err)
	}
	// 枪处于充电中，且有一个活跃预约
	if _, err := db.Exec(`UPDATE guns SET status='charging' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO reservations(id,gun_id,status,closed_at) VALUES(1,1,'active','')`); err != nil {
		t.Fatal(err)
	}

	b := make([]byte, 158)
	copy(b[0:16], noToBCD(testFlowNo, 16))
	copy(b[16:23], noToBCD("32068400000001", 7))
	b[23] = 0x01
	copy(b[112:116], putLE32(50000)) // 表计总电量 5 kWh

	gw := NewGateway(db)
	gw.handleTransaction(dc, Frame{Seq: 1, Cmd: 0x3B, Body: b})

	var gunStatus string
	_ = db.QueryRow(`SELECT status FROM guns WHERE id=1`).Scan(&gunStatus)
	if gunStatus != "idle" {
		t.Fatalf("gun status=%q want idle (gun must be released on 0x3B)", gunStatus)
	}
	var resStatus string
	_ = db.QueryRow(`SELECT status FROM reservations WHERE id=1`).Scan(&resStatus)
	if resStatus != "completed" {
		t.Fatalf("reservation status=%q want completed", resStatus)
	}
	// 回执必须成功
	raw := nextReply()
	if raw == nil {
		t.Fatal("no 0x40 reply")
	}
	f, err := parseFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Body) < 17 || f.Body[16] != 0x00 {
		t.Fatalf("ack result=%v want 0x00", f.Body)
	}
	t.Log("0x3B releases gun and reservation OK")
}

// TestTransactionDoesNotReleaseGunOnFailure 回归：0x3B 校验失败（枪号非法）时
// 不得释放枪 —— 否则一次伪造报文就能把正在充电的枪抢走。
func TestTransactionDoesNotReleaseGunOnFailure(t *testing.T) {
	dc, db, nextReply := newTestPeer(t, "32068400000001")
	if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no) VALUES(1,1,'charging',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE guns SET status='charging' WHERE id=1`); err != nil {
		t.Fatal(err)
	}

	b := make([]byte, 158)
	copy(b[0:16], noToBCD(testFlowNo, 16))
	copy(b[16:23], noToBCD("32068400000001", 7))
	b[23] = 0x00 // 非法枪号
	copy(b[112:116], putLE32(50000))

	gw := NewGateway(db)
	gw.handleTransaction(dc, Frame{Seq: 1, Cmd: 0x3B, Body: b})

	var gunStatus string
	_ = db.QueryRow(`SELECT status FROM guns WHERE id=1`).Scan(&gunStatus)
	if gunStatus != "charging" {
		t.Fatalf("gun status=%q must stay charging on rejected transaction", gunStatus)
	}
	raw := nextReply()
	if raw == nil {
		t.Fatal("no 0x40 reply")
	}
	f, err := parseFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Body) < 17 || f.Body[16] != 0x01 {
		t.Fatalf("ack result=%v want 0x01 (rejected)", f.Body)
	}
	t.Log("rejected transaction does not release gun OK")
}

// TestFlushPendingDropsExpiredCommands 回归：过期的 pending 指令不得补发。
//
// 用户早已离开车位时下的启机指令，如果在桩几小时后恢复联网时被执行，
// 就会凭空开充并扣费。指令必须带有效期。
func TestFlushPendingDropsExpiredCommands(t *testing.T) {
	dc, db, _ := newTestPeer(t, "32068400000001")
	// 一条已过期的 START（1 小时前就该送达）
	expired := clock.Format2(clock.Now().Add(-time.Hour))
	if _, err := db.Exec(`INSERT INTO device_commands(device_no,gun_code,command,payload,trade_no,status,created_at,expires_at)
		VALUES('32068400000001','3206840000000101','START','1','','pending',?,?)`, expired, expired); err != nil {
		t.Fatal(err)
	}
	// 一条仍在有效期内的 STOP
	fresh := clock.Format2(clock.Now().Add(time.Hour))
	if _, err := db.Exec(`INSERT INTO device_commands(device_no,gun_code,command,payload,trade_no,status,created_at,expires_at)
		VALUES('32068400000001','3206840000000101','STOP','1','','pending',?,?)`, expired, fresh); err != nil {
		t.Fatal(err)
	}

	gw := NewGateway(db)
	gw.mu.Lock()
	gw.conns["32068400000001"] = dc
	gw.mu.Unlock()

	gw.flushPending("32068400000001")

	var startStatus, stopStatus string
	_ = db.QueryRow(`SELECT status FROM device_commands WHERE command='START'`).Scan(&startStatus)
	_ = db.QueryRow(`SELECT status FROM device_commands WHERE command='STOP'`).Scan(&stopStatus)
	if startStatus != "expired" {
		t.Fatalf("expired START status=%q want expired (must not be delivered later)", startStatus)
	}
	if stopStatus != "sent" {
		t.Fatalf("valid STOP status=%q want sent", stopStatus)
	}
	t.Log("expired commands are dropped on flush OK")
}
