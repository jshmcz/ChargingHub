package device

import (
	"bufio"
	"database/sql"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"io"
	"net"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// testFlowNo 是符合协议格式的交易流水号：
// 桩号 7 位 + 枪号 2 位 + 年月日时分秒 12 位 + 自增序号 4 位 = 32 位。
// 早期测试里把这个串写成了 34 位，多了两个 0；noToBCD 会截断到 32 位，
// 于是「期望的流水号」与实际参与匹配的流水号不一致，掩盖了应答匹配逻辑的问题。
const testFlowNo = "32068400000001012026010212000001"

// deviceTestDB 建一套最小可用的设备侧测试库。
// 注意：station_tariffs 的 id 必须唯一，早期版本两行都用 id=1 导致
// 第二行（谷时段）插入失败，测试却用 Logf 而非 Fatalf 断言，把缺陷掩盖掉了。
func deviceTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, ddl := range []string{
		// device_no14 是 piles 的桩号尾 14 位物化列（生产库由迁移 + 触发器维护）。
		// 测试库这里显式建列并回填，让 resolvePile 走索引路径。
		`CREATE TABLE piles(id INTEGER PRIMARY KEY,device_no TEXT,device_no14 TEXT NOT NULL DEFAULT '',status TEXT,last_seen_at TEXT,station_id INTEGER,
			firmware_version TEXT NOT NULL DEFAULT '',health INTEGER NOT NULL DEFAULT 100,fault_count INTEGER NOT NULL DEFAULT 0,fault_note TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE guns(id INTEGER PRIMARY KEY,pile_id INTEGER,gun_no INTEGER,gun_code TEXT,status TEXT NOT NULL DEFAULT 'idle',
			device_status TEXT NOT NULL DEFAULT '',fault_code TEXT NOT NULL DEFAULT '',last_report_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE reservations(id INTEGER PRIMARY KEY,gun_id INTEGER,status TEXT NOT NULL DEFAULT 'pending',closed_at TEXT NOT NULL DEFAULT '')`,
		// 字段的 NOT NULL/DEFAULT 必须与生产 schema 一致：
		// 否则 Scan 到 NULL 会失败，rows.Next 仍返回 true，导致行被静默跳过。
		`CREATE TABLE orders(id INTEGER PRIMARY KEY,gun_id INTEGER,status TEXT,energy_wh INTEGER NOT NULL DEFAULT 0,trade_no TEXT NOT NULL DEFAULT '',energy_final INTEGER NOT NULL DEFAULT 0,last_report_at TEXT NOT NULL DEFAULT '',end_at TEXT NOT NULL DEFAULT '',start_at TEXT NOT NULL DEFAULT '',
			pile_amount_cents INTEGER NOT NULL DEFAULT 0,stop_reason TEXT NOT NULL DEFAULT '',gun_fault_code TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE energy_snapshots(id INTEGER PRIMARY KEY,order_id INTEGER,at TEXT,cumulative_wh INTEGER)`,
		`CREATE TABLE device_commands(id INTEGER PRIMARY KEY,device_no TEXT,gun_code TEXT,command TEXT,payload TEXT,trade_no TEXT NOT NULL DEFAULT '',status TEXT,created_at TEXT,acked_at TEXT,expires_at TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE order_anomalies(id INTEGER PRIMARY KEY,order_id INTEGER,device_no TEXT,reason TEXT,reported_wh INTEGER,booked_wh INTEGER,created_at TEXT)`,
		`CREATE TABLE stations(id INTEGER PRIMARY KEY,tariff_mode TEXT,price_cents_per_kwh INTEGER,service_fee_cents_per_kwh INTEGER,loss_percent REAL)`,
		`CREATE TABLE station_tariffs(id INTEGER PRIMARY KEY,station_id INTEGER,period_name TEXT,start_time TEXT,end_time TEXT,price_cents_per_kwh INTEGER,service_fee_cents_per_kwh INTEGER,enabled INTEGER)`,
		`CREATE TABLE wallets(id INTEGER PRIMARY KEY,tenant_id INTEGER,tenant_user_id INTEGER,balance_cents INTEGER,frozen_cents INTEGER)`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	// 回填 device_no14（生产库由触发器维护）。
	if _, err = db.Exec(`UPDATE piles SET device_no14=substr(device_no,-14)`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestGatewayE2E(t *testing.T) {
	db := deviceTestDB(t)
	defer db.Close()

	// 固件数据必须真的插入成功，插入失败要立刻报错而不是静默继续。
	inserts := []string{
		`INSERT INTO piles(id,device_no,status,station_id) VALUES(1,'32068400000001','offline',1)`,
		`INSERT INTO guns(id,pile_id,gun_no,gun_code) VALUES(1,1,1,'3206840000000101')`,
		`INSERT INTO orders(id,gun_id,status,start_at,trade_no) VALUES(1,1,'charging',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'')`,
		`INSERT INTO stations(id,tariff_mode,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent) VALUES(1,'tou',150,5,5)`,
		`INSERT INTO station_tariffs(id,station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled) VALUES(1,1,'峰','08:00','22:00',180,6,1)`,
		`INSERT INTO station_tariffs(id,station_id,period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh,enabled) VALUES(2,1,'谷','22:00','08:00',90,3,1)`,
	}
	for _, ins := range inserts {
		if _, err := db.Exec(ins); err != nil {
			t.Fatalf("fixture insert failed (%v): %s", err, ins)
		}
	}
	// 确认两行时段都真的入库了 —— 这正是旧测试漏掉的地方。
	var tariffCount int
	if err := db.QueryRow(`SELECT count(*) FROM station_tariffs WHERE station_id=1`).Scan(&tariffCount); err != nil {
		t.Fatal(err)
	}
	if tariffCount != 2 {
		t.Fatalf("station_tariffs rows=%d want 2 (one of the periods was never inserted)", tariffCount)
	}

	gw := NewGateway(db)
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	go func() {
		c, _ := srv.Accept()
		if c != nil {
			gw.handleConn(c)
		}
	}()

	conn, err := net.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	send := func(cmd byte, seq uint16, body []byte) Frame {
		frame, err := buildFrame(cmd, seq, body)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Write(frame); err != nil {
			t.Fatal(err)
		}
		raw, err := readTestFrame(conn)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parseFrame(raw)
		if err != nil {
			t.Fatalf("parse reply: %v (%x)", err, raw)
		}
		return f
	}
	// 0x01 登录：正文为 7B BCD 桩号 + 桩类型 + 枪数 + 协议版本 + 程序版本8 + 网络 + SIM10 + 运营商
	body := append(noToBCD("32068400000001", 7), 0x00, 0x02, 0x10)
	body = append(body, []byte("V1.6.0\x00\x00")...)
	body = append(body, 0x01)
	body = append(body, make([]byte, 10)...)
	body = append(body, 0x00)
	f := send(0x01, 0, body)
	if f.Cmd != 0x02 || f.Body[7] != 0x00 {
		t.Fatalf("login failed: cmd=%x body=%x", f.Cmd, f.Body)
	}
	t.Log("login OK")

	// 0x05 校验模型
	f = send(0x05, 1, append(noToBCD("32068400000001", 7), 0x00, 0x00))
	if f.Cmd != 0x06 {
		t.Fatalf("model check reply cmd=%x", f.Cmd)
	}
	t.Log("model check OK")

	// 0x09 拉取模型
	f = send(0x09, 2, noToBCD("32068400000001", 7))
	if f.Cmd != 0x0A {
		t.Fatalf("model reply cmd=%x", f.Cmd)
	}
	if len(f.Body) != 7+2+8*4+1+48 {
		t.Fatalf("model body len=%d want %d", len(f.Body), 7+2+32+1+48)
	}
	// 云快充 V1.6 要求计损比例置 0（平台侧统一算损耗，避免桩端二次放大）
	if f.Body[7+2+32] != 0 {
		t.Fatalf("loss ratio=%d want 0 (protocol requires 0)", f.Body[7+2+32])
	}
	// 48 段费率表：08:00 属峰段(1)，23:00 属谷段(3)。
	// 旧测试用 t.Logf 只打印不断言，费率表写错也发现不了。
	slotBase := 7 + 2 + 32 + 1
	if got := f.Body[slotBase+16]; got != 1 {
		t.Fatalf("08:00 slot rate=%d want 1 (峰)", got)
	}
	if got := f.Body[slotBase+46]; got != 3 {
		t.Fatalf("23:00 slot rate=%d want 3 (谷)", got)
	}
	t.Log("model OK: loss=0, 08:00 slot=峰, 23:00 slot=谷")

	// 0x13 遥测：累计电量 12.345 kWh = 123450 个 0.0001kWh 单位
	tel := make([]byte, 60)
	copy(tel[0:16], noToBCD(testFlowNo, 16))
	copy(tel[16:23], noToBCD("32068400000001", 7))
	tel[23] = 0x01
	tel[24] = 0x03
	copy(tel[46:50], putLE32(123450))
	copy(tel[50:54], putLE32(129622))
	telFrame, err := buildFrame(0x13, 3, tel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(telFrame); err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	var wh int64
	_ = db.QueryRow(`SELECT energy_wh FROM orders WHERE id=1`).Scan(&wh)
	if wh != 12345 {
		t.Fatalf("energy_wh=%d want 12345", wh)
	}
	t.Logf("telemetry OK: energy_wh=%d", wh)
}

func readTestFrame(conn net.Conn) ([]byte, error) {
	br := bufio.NewReader(conn)
	h, err := br.ReadByte()
	if err != nil {
		return nil, err
	}
	if h != 0x68 {
		return nil, ErrInvalidFrame
	}
	l, err := br.ReadByte()
	if err != nil {
		return nil, err
	}
	rest := make([]byte, int(l)+2)
	if _, err = io.ReadFull(br, rest); err != nil {
		return nil, err
	}
	return append([]byte{0x68, l}, rest...), nil
}

// newTestPeer 建一条带 devConn 的测试连接，并起一个 goroutine 吞掉写出的帧。
func newTestPeer(t *testing.T, deviceNo string) (*devConn, *sql.DB, func() []byte) {
	t.Helper()
	db := deviceTestDB(t)
	if _, err := db.Exec(`INSERT INTO piles(id,device_no,status,station_id) VALUES(1,'32068400000001','online',1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO guns(id,pile_id,gun_no,gun_code) VALUES(1,1,1,'3206840000000101')`); err != nil {
		t.Fatal(err)
	}
	client, server := net.Pipe()
	replies := make(chan []byte, 4)
	go func() {
		br := bufio.NewReader(server)
		for {
			h, err := br.ReadByte()
			if err != nil {
				return
			}
			if h != 0x68 {
				return
			}
			l, err := br.ReadByte()
			if err != nil {
				return
			}
			rest := make([]byte, int(l)+2)
			if _, err = io.ReadFull(br, rest); err != nil {
				return
			}
			replies <- append([]byte{0x68, l}, rest...)
		}
	}()
	dc := &devConn{conn: client, deviceNo: deviceNo}
	t.Cleanup(func() {
		_ = client.Close()
		_ = server.Close()
		db.Close()
	})
	return dc, db, func() []byte {
		select {
		case b := <-replies:
			return b
		case <-time.After(2 * time.Second):
			return nil
		}
	}
}

// TestTransactionUsesMeteredEnergy 回归：0x3B 必须取「表计总电量」(偏移112)，
// 而非「计损总电量」(偏移116)，否则平台再叠加 loss_percent 会双重放大扣费。
func TestTransactionUsesMeteredEnergy(t *testing.T) {
	dc, db, nextReply := newTestPeer(t, "32068400000001")
	if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no) VALUES(1,1,'charging',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'')`); err != nil {
		t.Fatal(err)
	}
	// 构造 0x3B：表计总电量=12345 Wh(偏移112)，计损总电量=12962 Wh(偏移116)
	b := make([]byte, 158)
	copy(b[0:16], noToBCD(testFlowNo, 16))
	copy(b[16:23], noToBCD("32068400000001", 7)) // 桩号在偏移16
	b[23] = 0x01
	copy(b[112:116], putLE32(123450)) // 表计总电量 12.345 kWh
	copy(b[116:120], putLE32(129620)) // 计损总电量 12.962 kWh（不应采用）

	gw := NewGateway(db)
	gw.handleTransaction(dc, Frame{Seq: 1, Cmd: 0x3B, Body: b})

	var wh int64
	var status string
	_ = db.QueryRow(`SELECT energy_wh,status FROM orders WHERE id=1`).Scan(&wh, &status)
	if wh != 12345 {
		t.Fatalf("energy_wh=%d want 12345 (metered, offset112), got loss value means double-count bug", wh)
	}
	if status != "pending_settle" {
		t.Fatalf("status=%q want pending_settle", status)
	}
	var snaps int
	_ = db.QueryRow(`SELECT count(*) FROM energy_snapshots WHERE order_id=1`).Scan(&snaps)
	if snaps != 1 {
		t.Fatalf("snapshots=%d want 1", snaps)
	}
	// 0x40 应答结果必须是成功
	raw := nextReply()
	if raw == nil {
		t.Fatal("no 0x40 reply")
	}
	f, err := parseFrame(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Cmd != 0x40 {
		t.Fatalf("reply cmd=0x%02X want 0x40", f.Cmd)
	}
	if len(f.Body) < 17 || f.Body[16] != 0x00 {
		t.Fatalf("ack result=%v want 0x00", f.Body)
	}
	t.Log("transaction metered energy OK (no double loss)")
}

// TestTransactionRejectsForgedEnergy 回归：伪造 0x3B（超大电量、冒用其它桩号、
// 流水号不匹配）必须被拒绝，且 0x40 回执结果必须是 0x01（非法账单），
// 否则桩端会删除本地账单而平台没有记录，造成账单永久丢失。
func TestTransactionRejectsForgedEnergy(t *testing.T) {
	cases := []struct {
		name       string
		connPile   string
		orderFlow  string
		reportFlow string
		energy     uint32
	}{
		{"冒用其它桩号", "32068400000002", "", testFlowNo, 123450},
		{"流水号不匹配", "32068400000001", "32068400000001012026010212000009", testFlowNo, 123450},
		{"超大伪造电量", "32068400000001", "", testFlowNo, 0xFFFFFFFF},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dc, db, nextReply := newTestPeer(t, c.connPile)
			if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no) VALUES(1,1,'charging',strftime('%Y-%m-%dT%H:%M:%SZ','now'),?)`, c.orderFlow); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 158)
			copy(b[0:16], noToBCD(c.reportFlow, 16))
			copy(b[16:23], noToBCD("32068400000001", 7))
			b[23] = 0x01
			copy(b[112:116], putLE32(c.energy))

			gw := NewGateway(db)
			gw.handleTransaction(dc, Frame{Seq: 1, Cmd: 0x3B, Body: b})

			// 订单电量必须保持为 0，不得被伪造数据覆盖
			var wh int64
			_ = db.QueryRow(`SELECT energy_wh FROM orders WHERE id=1`).Scan(&wh)
			if wh != 0 {
				t.Fatalf("forged energy was written: energy_wh=%d want 0", wh)
			}
			// 必须回 0x01 非法账单
			raw := nextReply()
			if raw == nil {
				t.Fatal("no 0x40 reply")
			}
			f, err := parseFrame(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Body) < 17 || f.Body[16] != 0x01 {
				t.Fatalf("ack result=%v want 0x01 (非法账单)", f.Body)
			}
		})
	}
}

// TestAckDeviceCommandUpdatesStatus 回归：ack 语句原先写成
// `UPDATE ... WHERE ... ORDER BY id DESC LIMIT 1`，SQLite 不支持该语法，
// 必然报错且错误被吞掉，导致指令永远停在 sent、无法确认也不会重发。
//
// 同时回归结果码极性：云快充 V1.6 的 0x33 启机回复里「启动结果」是
// 0x00 失败 / 0x01 成功（协议 8.4），早期实现按「非 0 即失败」统一处理，
// 把成功判成失败、把失败判成成功，两个方向都是灾难。
func TestAckDeviceCommandUpdatesStatus(t *testing.T) {
	cases := []struct {
		name       string
		result     byte
		wantStatus string
	}{
		{"启动成功(0x01)", 0x01, "acked"},
		{"启动失败(0x00)", 0x00, "failed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dc, db, _ := newTestPeer(t, "32068400000001")
			if _, err := db.Exec(`INSERT INTO device_commands(id,device_no,gun_code,command,payload,trade_no,status,created_at)
				VALUES(1,'32068400000001','3206840000000101','START','1','32068400000001012026010212000001','sent',strftime('%Y-%m-%dT%H:%M:%SZ','now'))`); err != nil {
				t.Fatal(err)
			}
			gw := NewGateway(db)
			// 0x33 启机回复：流水号16B + 桩号7B(偏移16) + 枪号 + 结果 + 原因
			body := make([]byte, 26)
			copy(body[0:16], noToBCD(testFlowNo, 16))
			copy(body[16:23], noToBCD("32068400000001", 7))
			body[23] = 0x01
			body[24] = c.result
			body[25] = 0x00

			gw.ackDeviceCommand(dc, Frame{Cmd: 0x33, Body: body}, "START")

			var status string
			_ = db.QueryRow(`SELECT status FROM device_commands WHERE id=1`).Scan(&status)
			if status != c.wantStatus {
				t.Fatalf("device_commands status=%q want %q", status, c.wantStatus)
			}
		})
	}
}

// TestResultPolarityPerFrame 回归：结果码极性逐帧不同，不能用统一的「非 0 即失败」。
func TestResultPolarityPerFrame(t *testing.T) {
	if !resultOK(0x33, 0x01) {
		t.Fatal("0x33 result 0x01 must mean success (protocol 8.4: 0x00 失败 / 0x01 成功)")
	}
	if resultOK(0x33, 0x00) {
		t.Fatal("0x33 result 0x00 must mean failure (protocol 8.4)")
	}
	if !resultOK(0x35, 0x01) {
		t.Fatal("0x35 result 0x01 must mean success")
	}
	if !resultOK(0x40, 0x00) {
		t.Fatal("0x40 result 0x00 must mean success")
	}
	if resultOK(0x57, 0x01) {
		t.Fatal("0x57 result 0x01 must mean failure")
	}
}

// TestAckRejectsForeignPile 回归：应答帧必须来自本连接登录的那台桩。
// 协议没有设备密钥，缺这道校验时任何客户端都能用他人桩号发 0x33，
// 把该桩该枪正在充电的订单置为 stopped（远程 DoS）。
func TestAckRejectsForeignPile(t *testing.T) {
	dc, db, _ := newTestPeer(t, "32068400000001")
	if _, err := db.Exec(`INSERT INTO device_commands(id,device_no,gun_code,command,payload,trade_no,status,created_at)
		VALUES(1,'32068400000002','3206840000000201','START','1','32068400000001012026010212000001','sent',strftime('%Y-%m-%dT%H:%M:%SZ','now'))`); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 26)
	copy(body[0:16], noToBCD(testFlowNo, 16))
	copy(body[16:23], noToBCD("32068400000002", 7))
	body[23] = 0x01
	body[24] = 0x00 // 失败
	body[25] = 0x00

	gw := NewGateway(db)
	gw.ackDeviceCommand(dc, Frame{Cmd: 0x33, Body: body}, "START")

	var status string
	_ = db.QueryRow(`SELECT status FROM device_commands WHERE id=1`).Scan(&status)
	if status != "sent" {
		t.Fatalf("ack from a foreign pile must be rejected, status=%q want sent (unchanged)", status)
	}
}

// TestSendCommandRecordsCommandWhenOnline 回归：在线下发的指令也必须落 device_commands。
// 早期实现只有「写失败」才落库，导致在线路径下所有应答帧都成了空操作 ——
// 「桩端拒绝启动」永远传不回平台，订单卡在 charging、枪永久锁死。
func TestSendCommandRecordsCommandWhenOnline(t *testing.T) {
	dc, db, _ := newTestPeer(t, "32068400000001")
	if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no)
		VALUES(1,1,'charging',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'')`); err != nil {
		t.Fatal(err)
	}
	gw := NewGateway(db)
	gw.mu.Lock()
	gw.conns["32068400000001"] = dc
	gw.mu.Unlock()

	gw.SendCommand("32068400000001", "3206840000000101", "START", "1")

	var status, tradeNo string
	err := db.QueryRow(`SELECT status,trade_no FROM device_commands WHERE device_no='32068400000001' AND command='START'`).Scan(&status, &tradeNo)
	if err != nil {
		t.Fatalf("online START was not recorded in device_commands: %v", err)
	}
	if status != "sent" {
		t.Fatalf("device_commands status=%q want sent", status)
	}
	if len(tradeNo) != 32 {
		t.Fatalf("trade_no=%q want a 32-digit BCD flow number", tradeNo)
	}
}

// TestTransactionOnSettledOrderIsIdempotent 回归：桩端补送离线账单时，
// 订单可能已被结算超时流程结掉。此时必须按幂等处理并回 0x00，
// 让桩端释放本地账单 —— 协议规定 0x01（非法账单）同样终止桩端重传，
// 回 0x01 会让账单永久滞留桩上、用户被少计费。
func TestTransactionOnSettledOrderIsIdempotent(t *testing.T) {
	cases := []struct {
		name        string
		bookedWh    int64
		reportedWh  uint32
		wantAnomaly int
	}{
		{"电量一致", 12345, 123450, 0},
		{"电量不一致", 10000, 123450, 1},
		// 回归：桩端补送的终值低于平台账面（表计回退/口径差异）。
		// 早期实现把 plausibleEnergy 放在 settled 幂等分支之前，
		// 电量倒退会被判为不可信 → ack(0x01) → 桩端账单永久滞留。
		// 已结算订单的补送只做对账，必须一律 ack(0x00) 让桩清账。
		{"补送电量低于账面", 10000, 50000, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dc, db, nextReply := newTestPeer(t, "32068400000001")
			if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no,energy_wh,end_at)
				VALUES(1,1,'settled',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'',?,strftime('%Y-%m-%dT%H:%M:%SZ','now'))`, c.bookedWh); err != nil {
				t.Fatal(err)
			}
			b := make([]byte, 158)
			copy(b[0:16], noToBCD(testFlowNo, 16))
			copy(b[16:23], noToBCD("32068400000001", 7))
			b[23] = 0x01
			copy(b[112:116], putLE32(c.reportedWh))

			gw := NewGateway(db)
			gw.handleTransaction(dc, Frame{Seq: 1, Cmd: 0x3B, Body: b})

			raw := nextReply()
			if raw == nil {
				t.Fatal("no 0x40 reply")
			}
			f, err := parseFrame(raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Body) < 17 || f.Body[16] != 0x00 {
				t.Fatalf("ack result=%v want 0x00 (must let the pile release its local bill)", f.Body)
			}
			var anomalies int
			_ = db.QueryRow(`SELECT count(*) FROM order_anomalies WHERE order_id=1`).Scan(&anomalies)
			if anomalies != c.wantAnomaly {
				t.Fatalf("order_anomalies rows=%d want %d", anomalies, c.wantAnomaly)
			}
		})
	}
}

// TestPlausibleEnergy 回归：伪造电量必须被合理性校验拦下。
func TestPlausibleEnergy(t *testing.T) {
	start := clock.Format2(clock.Now().Add(-10 * time.Minute))
	// 10 分钟充满 400kW → 上限约 400*600/1000 = 240kWh + 50kWh 容差 = 290kWh
	if !plausibleEnergy(0, 200_000, start) {
		t.Fatal("200kWh in 10min should be plausible")
	}
	if plausibleEnergy(0, 500_000, start) {
		t.Fatal("500kWh in 10min should be rejected")
	}
	if plausibleEnergy(100_000, 50_000, start) {
		t.Fatal("energy decrease should be rejected")
	}
	if plausibleEnergy(0, 3_000_000, start) {
		t.Fatal("energy above absolute cap should be rejected")
	}
	t.Log("energy plausibility OK")
}

// TestPeriodAtMinHandlesDuplicatedNames 回归：同名时段（如早峰/晚峰）都必须按时间命中。
//
// 早期实现用 map[string]tariffPeriod 按名称索引时段，同名两段互相覆盖，
// 第一段的时间范围整个丢失，桩屏把那段显示成默认平段价，
// 与平台按时间匹配算出的账单不一致（钱款争议）。
// 平台侧 calcCharge 用 slice 匹配，网关侧必须一致。
func TestPeriodAtMinHandlesDuplicatedNames(t *testing.T) {
	periods := []tariffPeriod{
		{name: "谷", start: "00:00", end: "07:00", price: 38},
		{name: "峰", start: "07:00", end: "12:00", price: 58},
		{name: "峰", start: "12:00", end: "22:00", price: 58},
		{name: "谷", start: "22:00", end: "24:00", price: 38},
	}
	cases := []struct {
		minute int
		want   string
	}{
		{0, "谷"},
		{6*60 + 30, "谷"},
		{7 * 60, "峰"},     // 早峰起点
		{11*60 + 30, "峰"}, // 早峰终点前
		{12 * 60, "峰"},    // 晚峰起点 —— 早期实现此处会失配
		{21*60 + 30, "峰"},
		{22 * 60, "谷"},
		{23*60 + 30, "谷"},
	}
	for _, c := range cases {
		if got := periodAtMin(c.minute, periods); got != c.want {
			t.Errorf("periodAtMin(%d)=%q want %q", c.minute, got, c.want)
		}
	}
}

// TestSettledOrderRetransmitAnomalyDedup 回归：已结算订单的 0x3B 补送若电量偏低，
// 桩端会因未收到 ack 而反复重传（协议最多 3 次）。此类差异只应记一条 anomaly，
// 且每次都必须回 0x00 让桩端清账 —— 否则：
//   - 异常表被同一笔差异刷屏，人工对账被淹没；
//   - 某一轮回 0x01 会让桩端放弃重传、本地账单永久滞留。
//
// 生产库 v7 迁移在 order_anomalies 上建了业务键唯一索引，
// recordAnomaly 用 INSERT OR IGNORE；这里显式建同名索引模拟生产库。
func TestSettledOrderRetransmitAnomalyDedup(t *testing.T) {
	dc, db, nextReply := newTestPeer(t, "32068400000001")
	if _, err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_anomaly_dedup
		ON order_anomalies(order_id,device_no,reason,reported_wh,booked_wh)`); err != nil {
		t.Fatal(err)
	}
	// 已结算订单账面 10000 Wh，桩端补送 5000 Wh（偏低）。
	if _, err := db.Exec(`INSERT INTO orders(id,gun_id,status,start_at,trade_no,energy_wh,end_at)
		VALUES(1,1,'settled',strftime('%Y-%m-%dT%H:%M:%SZ','now'),'',10000,strftime('%Y-%m-%dT%H:%M:%SZ','now'))`); err != nil {
		t.Fatal(err)
	}

	frame := func() Frame {
		b := make([]byte, 158)
		copy(b[0:16], noToBCD(testFlowNo, 16))
		copy(b[16:23], noToBCD("32068400000001", 7))
		b[23] = 0x01
		copy(b[112:116], putLE32(50000)) // 表计总电量 0.0001 度 → 50000 = 5 度 = 5000 Wh
		return Frame{Seq: 1, Cmd: 0x3B, Body: b}
	}

	gw := NewGateway(db)
	for i := 0; i < 3; i++ {
		gw.handleTransaction(dc, frame())
		raw := nextReply()
		if raw == nil {
			t.Fatalf("第 %d 次补送没有 0x40 应答", i+1)
		}
		f, err := parseFrame(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Body) < 17 || f.Body[16] != 0x00 {
			t.Fatalf("第 %d 次补送 ack=%v want 0x00", i+1, f.Body)
		}
	}

	var anomalies int
	if err := db.QueryRow(`SELECT count(*) FROM order_anomalies WHERE order_id=1`).Scan(&anomalies); err != nil {
		t.Fatal(err)
	}
	if anomalies != 1 {
		t.Fatalf("同一差异重传 3 次记了 %d 条 anomaly，want 1", anomalies)
	}
}
