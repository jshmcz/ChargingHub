package device

import (
	"bufio"
	"database/sql"
	"io"
	"net"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestGatewayE2E(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, ddl := range []string{
		`CREATE TABLE piles(id INTEGER PRIMARY KEY,device_no TEXT,status TEXT,last_seen_at TEXT,station_id INTEGER)`,
		`CREATE TABLE guns(id INTEGER PRIMARY KEY,pile_id INTEGER,gun_no INTEGER,gun_code TEXT)`,
		`CREATE TABLE orders(id INTEGER PRIMARY KEY,gun_id INTEGER,status TEXT,energy_wh INTEGER,trade_no TEXT,last_report_at TEXT,end_at TEXT)`,
		`CREATE TABLE energy_snapshots(id INTEGER PRIMARY KEY,order_id INTEGER,at TEXT,cumulative_wh INTEGER)`,
		`CREATE TABLE device_commands(id INTEGER PRIMARY KEY,device_no TEXT,gun_code TEXT,command TEXT,payload TEXT,status TEXT,created_at TEXT,acked_at TEXT)`,
		`CREATE TABLE stations(id INTEGER PRIMARY KEY,tariff_mode TEXT,price_cents_per_kwh INTEGER,service_fee_cents_per_kwh INTEGER,loss_percent REAL)`,
		`CREATE TABLE station_tariffs(id INTEGER PRIMARY KEY,station_id INTEGER,period_name TEXT,start_time TEXT,end_time TEXT,price_cents_per_kwh INTEGER,service_fee_cents_per_kwh INTEGER,enabled INTEGER)`,
	} {
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = db.Exec(`INSERT INTO piles(id,device_no,status,station_id) VALUES(1,'32068400000001','offline',1)`)
	_, _ = db.Exec(`INSERT INTO guns(id,pile_id,gun_no,gun_code) VALUES(1,1,1,'3206840000000101')`)
	_, _ = db.Exec(`INSERT INTO orders(id,gun_id,status) VALUES(1,1,'charging')`)
	_, _ = db.Exec(`INSERT INTO stations(id,tariff_mode,price_cents_per_kwh,service_fee_cents_per_kwh,loss_percent) VALUES(1,'tou',150,5,5)`)
	_, _ = db.Exec(`INSERT INTO station_tariffs VALUES(1,1,'峰','08:00','22:00',180,6,1)`)
	_, _ = db.Exec(`INSERT INTO station_tariffs VALUES(1,1,'谷','22:00','08:00',90,3,1)`)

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
		if _, err := conn.Write(buildFrame(cmd, seq, body)); err != nil {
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
	if f.Body[7+2+32] != 5 {
		t.Fatalf("loss ratio=%d want 5", f.Body[7+2+32])
	}
	t.Logf("model OK: loss=%d, 08:00 slot=%d, 23:00 slot=%d", f.Body[41], f.Body[42+16], f.Body[42+46])

	// 0x13 遥测：累计电量 12.345 kWh = 123450 个 0.0001kWh 单位
	tel := make([]byte, 60)
	copy(tel[0:16], noToBCD("3206840000000101202601021200000001", 16))
	copy(tel[16:23], noToBCD("32068400000001", 7))
	tel[23] = 0x01
	tel[24] = 0x03
	copy(tel[46:50], putLE32(123450))
	copy(tel[50:54], putLE32(129622))
	if _, err := conn.Write(buildFrame(0x13, 3, tel)); err != nil {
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
	if _, err := io.ReadFull(br, rest); err != nil {
		return nil, err
	}
	return append([]byte{0x68, l}, rest...), nil
}
