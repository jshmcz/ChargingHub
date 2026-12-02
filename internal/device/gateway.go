package device

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Gateway 是云快充 V1.6 TCP 网关。
// 设备上线后必须发 0x01 登录认证（帧内 BCD 桩编号），平台校验桩编号存在即回 0x02；
// 协议没有设备密钥字段，不再做 secret 比对。
type Gateway struct {
	DB    *sql.DB
	mu    sync.Mutex
	conns map[string]net.Conn
	seq   uint32
	log   *log.Logger
}

func NewGateway(db *sql.DB) *Gateway {
	return &Gateway{DB: db, conns: map[string]net.Conn{}, log: log.New(os.Stdout, "[device] ", log.LstdFlags)}
}

func (g *Gateway) nextSeq() uint16 {
	return uint16(atomic.AddUint32(&g.seq, 1) & 0xFFFF)
}

func (g *Gateway) Start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	g.log.Printf("device gateway (Yunkuaichong V1.6) listening on %s", addr)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				g.log.Printf("accept: %v", err)
				continue
			}
			go g.handleConn(conn)
		}
	}()
	return nil
}

// handleConn 按标准帧格式拆包：0x68 + 数据长度 + 长度所指示的后续字节 + CRC。
func (g *Gateway) handleConn(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
		b, err := reader.ReadByte()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				g.log.Printf("read: %v", err)
			}
			return
		}
		if b != frameStart {
			continue
		}
		lenByte, err := reader.ReadByte()
		if err != nil {
			return
		}
		rest := make([]byte, int(lenByte)+2) // 序列号2+加密1+类型1+消息体N+CRC2
		if _, err = io.ReadFull(reader, rest); err != nil {
			return
		}
		raw := append([]byte{frameStart, lenByte}, rest...)
		frame, err := parseFrame(raw)
		if err != nil {
			g.log.Printf("bad frame: %v (% x)", err, raw)
			continue
		}
		if frame.Encrypted != noEncrypt {
			g.log.Printf("encrypted frame ignored from %s", conn.RemoteAddr())
			continue
		}
		g.handleFrame(conn, frame)
	}
}

func (g *Gateway) reply(conn net.Conn, req Frame, cmd byte, body []byte) {
	_, _ = conn.Write(buildFrame(cmd, req.Seq, body))
}

func (g *Gateway) handleFrame(conn net.Conn, f Frame) {
	switch f.Cmd {
	case 0x01: // 充电桩登录认证
		g.handleLogin(conn, f)
	case 0x03: // 心跳包
		g.handleHeartbeat(conn, f)
	case 0x05: // 计费模型验证请求
		g.handleModelCheck(conn, f)
	case 0x09: // 计费模型请求
		g.handleModelRequest(conn, f)
	case 0x13: // 上传实时监测数据
		g.handleTelemetry(f)
	case 0x3B: // 交易记录
		g.handleTransaction(conn, f)
	case 0x33: // 远程启动充电命令回复
		g.ackDeviceCommand(f, "START")
	case 0x35: // 远程停机命令回复
		g.ackDeviceCommand(f, "STOP")
	case 0x57: // 计费模型应答
		g.ackDeviceCommand(f, "PARAM")
	case 0x91: // 远程重启应答
		g.ackDeviceCommand(f, "REBOOT")
	default:
		// 桩主动上送的 BMS 过程帧（0x15/0x17/0x19/0x1B/0x21/0x23/0x25）无需应答。
	}
}

// resolvePile 用 14 位 BCD 桩编号查库。兼容历史 16 位桩编号（取其低 14 位）。
func (g *Gateway) resolvePile(no string) (string, error) {
	if no == "" {
		return "", errors.New("invalid BCD device number")
	}
	var deviceNo string
	// 新桩 14 位直接匹配；历史 14~16 位桩号按低 14 位匹配。
	err := g.DB.QueryRow(`SELECT device_no FROM piles WHERE device_no=? OR substr(device_no,-14)=? LIMIT 1`, no, no).Scan(&deviceNo)
	return deviceNo, err
}

// handleLogin 0x01 -> 0x02。登录成功消息体：桩编号 7B + 结果 1B(0x00 成功)。
func (g *Gateway) handleLogin(conn net.Conn, f Frame) {
	no := f.DeviceNo
	body := noToBCD(no, 7)
	if len(f.Body) < 7 {
		body = f.Body
	}
	deviceNo, err := g.resolvePile(no)
	if err != nil {
		g.reply(conn, f, 0x02, append(append([]byte(nil), body...), 0x01))
		return
	}
	_, _ = g.DB.Exec(`UPDATE piles SET status='online',last_seen_at=? WHERE device_no=?`, nowStr(), deviceNo)
	g.mu.Lock()
	g.conns[deviceNo] = conn
	g.mu.Unlock()
	g.reply(conn, f, 0x02, append(append([]byte(nil), body...), 0x00))
	g.log.Printf("pile %s logged in from %s", deviceNo, conn.RemoteAddr())
	g.flushPending(deviceNo)
}

// handleHeartbeat 0x03 -> 0x04。消息体：桩编号 7B + 枪号 1B + 枪状态 1B。
func (g *Gateway) handleHeartbeat(conn net.Conn, f Frame) {
	no := f.DeviceNo
	deviceNo, err := g.resolvePile(no)
	if err != nil {
		return
	}
	_, _ = g.DB.Exec(`UPDATE piles SET status='online',last_seen_at=? WHERE device_no=?`, nowStr(), deviceNo)
	body := append([]byte(nil), noToBCD(no, 7)...)
	if len(f.Body) >= 8 {
		body = append(body, f.Body[7])
	} else {
		body = append(body, 0x01)
	}
	body = append(body, 0x00)
	g.reply(conn, f, 0x04, body)
}

// handleModelCheck 0x05 -> 0x06。始终告知模型不一致，让桩发起 0x09 拉取最新模型。
func (g *Gateway) handleModelCheck(conn net.Conn, f Frame) {
	body := append([]byte(nil), noToBCD(f.DeviceNo, 7)...)
	body = append(body, 0x01, 0x00, 0x01) // 模型编号 0100 + 结果 0x01（不一致）
	g.reply(conn, f, 0x06, body)
}

// handleModelRequest 0x09 -> 0x0A：按场站资费生成 48 个半小时费率段并下发，含计损比例。
func (g *Gateway) handleModelRequest(conn net.Conn, f Frame) {
	deviceNo, err := g.resolvePile(f.DeviceNo)
	if err != nil {
		return
	}
	model, err := g.tariffModel(deviceNo)
	if err != nil {
		g.log.Printf("tariff model for %s: %v", deviceNo, err)
		return
	}
	g.reply(conn, f, 0x0A, model)
	g.log.Printf("tariff model sent to %s (%d bytes)", deviceNo, len(model))
}

// handleTelemetry 0x13：交易流水号16B + 桩编号7B + 枪号1B + 状态1B + 归位1B + 插枪1B +
// 输出电压2B + 输出电流2B + 枪线温度1B + 枪线编码8B + SOC1B + 电池温度1B +
// 累计充电时间2B + 剩余时间2B + 充电度数4B(0.0001度) + 计损充电度数4B +
// 已充金额4B + 硬件故障2B = 60 字节。
func (g *Gateway) handleTelemetry(f Frame) {
	b := f.Body
	if len(b) < 60 {
		return
	}
	// 0x13 的桩号位于流水号之后（偏移 16），不是帧首，不能用 f.DeviceNo。
	deviceNo, err := g.resolvePile(bcdToNo(b[16:23]))
	if err != nil {
		return
	}
	gunNo := byteFromBCD(b[23])
	if gunNo <= 0 {
		gunNo = 1
	}
	// 表计电量（kWh×10000）转 Wh：0.0001 kWh = 0.1 Wh。损耗由平台统一计算，不用桩端计损值。
	energyWh := int64(leUint32(b[46:50]) / 10)
	var gunID int64
	if err := g.DB.QueryRow(`SELECT g.id FROM guns g JOIN piles p ON p.id=g.pile_id
		WHERE p.device_no=? AND g.gun_no=?`, deviceNo, gunNo).Scan(&gunID); err != nil {
		return
	}
	var orderID int64
	if err := g.DB.QueryRow(`SELECT id FROM orders WHERE gun_id=? AND status='charging' ORDER BY id DESC LIMIT 1`, gunID).Scan(&orderID); err != nil {
		return
	}
	at := nowStr()
	_, _ = g.DB.Exec(`UPDATE orders SET energy_wh=?,last_report_at=? WHERE id=?`, energyWh, at, orderID)
	_, _ = g.DB.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(?,?,?)`, orderID, at, energyWh)
}

// handleTransaction 0x3B -> 0x40：交易记录确认。取计损总电量（偏移 116，0.0001 度）作为订单最终电量。
func (g *Gateway) handleTransaction(conn net.Conn, f Frame) {
	b := f.Body
	if len(b) < 158 {
		return
	}
	g.reply(conn, f, 0x40, append(append([]byte(nil), b[:16]...), 0x00)) // 流水号原样回显 + 结果 0x00

	deviceNo, err := g.resolvePile(bcdToNo(b[16:23]))
	if err != nil {
		return
	}
	gunNo := byteFromBCD(b[23])
	energyWh := int64(leUint32(b[116:120]) / 10)
	var gunID int64
	if err := g.DB.QueryRow(`SELECT g.id FROM guns g JOIN piles p ON p.id=g.pile_id
		WHERE p.device_no=? AND g.gun_no=?`, deviceNo, gunNo).Scan(&gunID); err != nil {
		return
	}
	var orderID int64
	if err := g.DB.QueryRow(`SELECT id FROM orders WHERE gun_id=? AND status='charging' ORDER BY id DESC LIMIT 1`, gunID).Scan(&orderID); err != nil {
		return
	}
	_, _ = g.DB.Exec(`UPDATE orders SET energy_wh=?,end_at=? WHERE id=?`, energyWh, nowStr(), orderID)
}

func (g *Gateway) ackDeviceCommand(f Frame, command string) {
	_, _ = g.DB.Exec(`UPDATE device_commands SET status='acked',acked_at=? WHERE device_no=? AND command=? AND status IN ('pending','sent') ORDER BY id DESC LIMIT 1`,
		nowStr(), f.DeviceNo, strings.ToUpper(command))
}

// tariffModel 生成 0x0A/0x58 计费模型消息体：
// 桩编号7 + 模型编号2 + 尖/峰/平/谷 电费+服务费各4B(元/度×100000) + 计损比例1B + 48 段费率号。
func (g *Gateway) tariffModel(deviceNo string) ([]byte, error) {
	var stationID int64
	var mode string
	var defPrice, defService int64
	var loss float64
	err := g.DB.QueryRow(`SELECT p.station_id,s.tariff_mode,s.price_cents_per_kwh,s.service_fee_cents_per_kwh,s.loss_percent
		FROM piles p JOIN stations s ON s.id=p.station_id WHERE p.device_no=?`, deviceNo).
		Scan(&stationID, &mode, &defPrice, &defService, &loss)
	if err != nil {
		return nil, err
	}
	periods := map[string]tariffPeriod{
		"尖": {name: "尖", price: defPrice, service: defService},
		"峰": {name: "峰", price: defPrice, service: defService},
		"平": {name: "平", price: defPrice, service: defService},
		"谷": {name: "谷", price: defPrice, service: defService},
	}
	rows, err := g.DB.Query(`SELECT period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh
		FROM station_tariffs WHERE station_id=? AND enabled=1 ORDER BY id`, stationID)
	if err == nil {
		for rows.Next() {
			var p tariffPeriod
			if rows.Scan(&p.name, &p.start, &p.end, &p.price, &p.service) == nil {
				periods[p.name] = p
			}
		}
		rows.Close()
	}

	out := append([]byte(nil), noToBCD(deviceNo, 7)...)
	out = append(out, 0x01, 0x00) // 计费模型编号固定 0100
	for _, name := range []string{"尖", "峰", "平", "谷"} {
		p := periods[name]
		out = append(out, putLE32(uint32(p.price*1000))...)
		out = append(out, putLE32(uint32(p.service*1000))...)
	}
	// 计损比例：协议单位百分比整数。平台侧已按 loss_percent 放大计费电量，
	// 设备侧下发同值，使桩屏幕显示与平台账单一致。
	lossInt := int(loss + 0.5)
	if lossInt < 0 {
		lossInt = 0
	}
	if lossInt > 100 {
		lossInt = 100
	}
	out = append(out, byte(lossInt))

	for i := 0; i < 48; i++ { // 48 个半小时段，00:00 起
		code := byte(2) // 默认平段
		if mode == "tou" {
			if p := periodAtMin(i*30, periods); p != "" {
				switch p {
				case "尖":
					code = 0
				case "峰":
					code = 1
				case "平":
					code = 2
				case "谷":
					code = 3
				}
			}
		}
		out = append(out, code)
	}
	return out, nil
}

type tariffPeriod struct {
	name, start, end string
	price, service   int64
}

func periodAtMin(minute int, periods map[string]tariffPeriod) string {
	for _, name := range []string{"尖", "峰", "平", "谷"} {
		p, ok := periods[name]
		if !ok || p.start == "" || p.end == "" {
			continue
		}
		s, e := hhmmMin(p.start), hhmmMin(p.end)
		if s < 0 || e < 0 || s == e {
			continue
		}
		if e > s {
			if minute >= s && minute < e {
				return name
			}
		} else if minute >= s || minute < e { // 跨天
			return name
		}
	}
	return ""
}

func hhmmMin(s string) int {
	s = strings.TrimSpace(s)
	if len(s) != 5 || s[2] != ':' {
		return -1
	}
	h, e1 := strconv.Atoi(s[:2])
	m, e2 := strconv.Atoi(s[3:])
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return -1
	}
	return h*60 + m
}

func commandByte(command string) byte {
	switch strings.ToUpper(command) {
	case "START":
		return 0x34 // 运营平台远程控制启机
	case "STOP":
		return 0x36 // 运营平台远程停机
	case "PARAM":
		return 0x58 // 计费模型设置
	case "REBOOT":
		return 0x92 // 远程重启
	default:
		return 0x34
	}
}

// SendCommand 向在线设备下发标准指令；离线时落库等待上线后补发。
// payload 为订单号（START/STOP 时用于生成交易流水号）。
func (g *Gateway) SendCommand(deviceNo, gunCode, command, payload string) bool {
	if deviceNo == "" {
		return false
	}
	seq := g.nextSeq()
	body, err := g.commandBody(deviceNo, gunCode, command, payload, seq)
	if err != nil {
		g.log.Printf("build command %s: %v", command, err)
		return false
	}
	g.mu.Lock()
	conn := g.conns[deviceNo]
	g.mu.Unlock()
	if conn != nil {
		if _, err = conn.Write(buildFrame(commandByte(command), seq, body)); err == nil {
			return true
		}
		g.mu.Lock()
		delete(g.conns, deviceNo)
		g.mu.Unlock()
	}
	_, _ = g.DB.Exec(`INSERT INTO device_commands(device_no,gun_code,command,payload,status,created_at)
		VALUES(?,?,?,?,?,?)`, deviceNo, gunCode, strings.ToUpper(command), payload, "pending", nowStr())
	return false
}

func (g *Gateway) commandBody(deviceNo, gunCode, command, payload string, seq uint16) ([]byte, error) {
	bcd := noToBCD(deviceNo, 7)
	gunNo := parseGunNo(gunCode)
	switch strings.ToUpper(command) {
	case "START":
		orderID, _ := strconv.ParseInt(payload, 10, 64)
		// 重试时复用同一笔订单的流水号，保证鉴权/实时/账单三处流水号一致。
		var tradeNo string
		if orderID > 0 {
			_ = g.DB.QueryRow(`SELECT trade_no FROM orders WHERE id=?`, orderID).Scan(&tradeNo)
		}
		if len(digitsOnly(tradeNo)) != 32 {
			tradeNo = flowNo(deviceNo, gunNo, uint32(seq))
			if orderID > 0 {
				_, _ = g.DB.Exec(`UPDATE orders SET trade_no=? WHERE id=?`, tradeNo, orderID)
			}
		}
		body := noToBCD(tradeNo, 16)
		body = append(body, bcd...)
		body = append(body, bcdByte(gunNo))
		body = append(body, make([]byte, 8)...) // 逻辑卡号（平台用户无卡，置零）
		body = append(body, make([]byte, 8)...) // 物理卡号
		body = append(body, putLE32(0)...)      // 账户余额由平台侧钱包控制，不依赖桩端
		return body, nil
	case "STOP":
		return append(append([]byte(nil), bcd...), bcdByte(gunNo)), nil
	case "PARAM":
		return g.tariffModel(deviceNo)
	case "REBOOT":
		return append(append([]byte(nil), bcd...), 0x01), nil
	default:
		return nil, fmt.Errorf("unknown command %s", command)
	}
}

func (g *Gateway) flushPending(deviceNo string) {
	rows, err := g.DB.Query(`SELECT id,gun_code,command,payload FROM device_commands WHERE device_no=? AND status='pending' ORDER BY id`, deviceNo)
	if err != nil {
		return
	}
	type cmd struct {
		id                 int64
		gun, name, payload string
	}
	var cmds []cmd
	for rows.Next() {
		var c cmd
		if rows.Scan(&c.id, &c.gun, &c.name, &c.payload) == nil {
			cmds = append(cmds, c)
		}
	}
	rows.Close()
	g.mu.Lock()
	conn := g.conns[deviceNo]
	g.mu.Unlock()
	if conn == nil {
		return
	}
	for _, c := range cmds {
		seq := g.nextSeq()
		body, err := g.commandBody(deviceNo, c.gun, c.name, c.payload, seq)
		if err != nil {
			continue
		}
		if _, err = conn.Write(buildFrame(commandByte(c.name), seq, body)); err != nil {
			return
		}
		_, _ = g.DB.Exec(`UPDATE device_commands SET status='sent',acked_at=? WHERE id=?`, nowStr(), c.id)
	}
}

func (g *Gateway) Logf(format string, args ...any) {
	g.log.Printf(fmt.Sprintf(format, args...))
}

func nowStr() string {
	return time.Now().Format(time.RFC3339)
}
