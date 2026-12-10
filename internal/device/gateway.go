package device

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"github.com/jshmcz/ChargingHub/internal/clock"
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
	conns map[string]*devConn
	log   *log.Logger
	// liveConns 当前已建立的桩连接数，用于连接数上限保护。
	liveConns int32
	// dev14Col 表示 piles 表是否存在 device_no14 物化列。
	// 该列由应用层迁移创建；若网关先于迁移启动（极少见，或运维手工建库），
	// 这里回退到旧的 substr() 写法，保证设备接入不会因为缺列而全线中断。
	dev14Col bool
}

func NewGateway(db *sql.DB) *Gateway {
	g := &Gateway{DB: db, conns: map[string]*devConn{}, log: log.New(os.Stdout, "[device] ", log.LstdFlags)}
	g.dev14Col = columnExists(db, "piles", "device_no14")
	if !g.dev14Col {
		g.log.Printf("piles.device_no14 missing, falling back to substr() matching (run migrations to enable index)")
	}
	return g
}

// columnExists 检查表是否包含指定列。
func columnExists(db *sql.DB, table, col string) bool {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && name == col {
			return true
		}
	}
	return false
}

// devConn 封装一条已建立的桩连接。
// 写帧必须串行：net.Conn.Write 不是并发安全的，而应答(g.reply)、
// 远程指令(SendCommand)、离线补发(flushPending) 会从不同 goroutine
// 写同一条连接，并发写会导致两帧字节交织、CRC 校验失败。
type devConn struct {
	conn net.Conn
	wmu  sync.Mutex
	// deviceNo 是本连接登录(0x01)时绑定的桩号；未登录为空。
	// 交易帧(0x3B/0x13)必须与之一致，防止一个连接伪造其它桩的数据。
	deviceNo string
	// seq 是本连接的下行序列号计数器。协议要求序列号「每连接从 0 开始递增」，
	// 早期实现用全局共享计数器，导致多桩并发时序列号跳号，桩端可能拒收。
	seq uint32
}

// nextSeq 取本连接的下行序列号：先取值再自增，首帧为 0。
// atomic.AddUint32 返回自增后的值，减 1 即本次应使用的序号。
func (d *devConn) nextSeq() uint16 {
	return uint16((atomic.AddUint32(&d.seq, 1) - 1) & 0xFFFF)
}

// write 串行写出一帧，并设置写超时，避免桩端不读取时 goroutine 永久阻塞。
func (d *devConn) write(cmd byte, seq uint16, body []byte) error {
	frame, err := buildFrame(cmd, seq, body)
	if err != nil {
		return err
	}
	d.wmu.Lock()
	defer d.wmu.Unlock()
	_ = d.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	defer d.conn.SetWriteDeadline(time.Time{})
	_, err = d.conn.Write(frame)
	return err
}

// maxDeviceConns 桩连接数上限。
// 网关与 API 共用同一个 SQLite 连接池（SetMaxOpenConns(1)），
// 海量空连接会各占一个 goroutine 与 fd，2000 条 TCP 即可拖垮整站。
const maxDeviceConns = 512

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
			if n := atomic.AddInt32(&g.liveConns, 1); n > maxDeviceConns {
				atomic.AddInt32(&g.liveConns, -1)
				g.log.Printf("reject connection from %s: live connections exceed limit %d", conn.RemoteAddr(), maxDeviceConns)
				_ = conn.Close()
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
	defer atomic.AddInt32(&g.liveConns, -1)
	dc := &devConn{conn: conn}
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
			// 本平台只实现不加密传输。桩端若配置了 3DES，这里会持续丢帧，
			// 现场表现为「桩在线但平台收不到任何数据」，必须给出明确指引。
			g.log.Printf("encrypted frame (3DES) from %s ignored: platform only supports plain frames, "+
				"please disable encryption on the pile side", conn.RemoteAddr())
			continue
		}
		g.handleFrame(dc, frame)
	}
}

func (g *Gateway) reply(dc *devConn, req Frame, cmd byte, body []byte) {
	if err := dc.write(cmd, req.Seq, body); err != nil {
		g.log.Printf("write frame cmd=0x%02X: %v", cmd, err)
	}
}

func (g *Gateway) handleFrame(dc *devConn, f Frame) {
	switch f.Cmd {
	case 0x01: // 充电桩登录认证
		g.handleLogin(dc, f)
	case 0x03: // 心跳包
		g.handleHeartbeat(dc, f)
	case 0x05: // 计费模型验证请求
		g.handleModelCheck(dc, f)
	case 0x09: // 计费模型请求
		g.handleModelRequest(dc, f)
	case 0x13: // 上传实时监测数据
		g.handleTelemetry(dc, f)
	case 0x3B: // 交易记录
		g.handleTransaction(dc, f)
	case 0x33: // 远程启动充电命令回复
		g.ackDeviceCommand(dc, f, "START")
	case 0x35: // 远程停机命令回复
		g.ackDeviceCommand(dc, f, "STOP")
	case 0x57: // 计费模型应答
		g.ackDeviceCommand(dc, f, "PARAM")
	case 0x91: // 远程重启应答
		g.ackDeviceCommand(dc, f, "REBOOT")
	default:
		// 桩主动上送的 BMS 过程帧（0x15/0x17/0x19/0x1B/0x21/0x23/0x25）无需应答。
		// 其余未实现的命令字要留下痕迹：现场「桩在线但平台收不到数据」时，
		// 唯一的线索就是这里的日志。静默忽略会让问题无法定位。
		g.log.Printf("unhandled uplink cmd=0x%02X from %s (len=%d)", f.Cmd, dc.conn.RemoteAddr(), len(f.Body))
	}
}

// boundToPile 校验报文的桩号与本连接登录时绑定的桩号一致。
//
// 云快充 V1.6 的登录帧（0x01）只有桩编号、没有设备密钥，登录本身不构成强认证；
// 但「一条 TCP 连接只能代表一台桩」是协议的隐含约束。若不校验，
// 任何能连到 35447 的客户端都可以用任意已注册的桩号发帧：
// 伪造 0x33 应答能把他人正在充电的订单置为 stopped，伪造 0x13/0x3B
// 还能往他人订单里灌入伪造电量。
func (g *Gateway) boundToPile(dc *devConn, deviceNo string, cmd byte) bool {
	if deviceNo == "" || dc.deviceNo == "" || dc.deviceNo != deviceNo {
		g.log.Printf("frame rejected: pile %q != connection pile %q (cmd=0x%02X)", deviceNo, dc.deviceNo, cmd)
		return false
	}
	return true
}

// resolvePile 用 14 位 BCD 桩编号查库。兼容历史 16 位桩编号（取其低 14 位）。
//
// 早期实现是：
//
//	SELECT device_no FROM piles WHERE device_no=? OR substr(device_no,-14)=? LIMIT 1
//
// substr() 是对列做函数调用，SQLite 无法使用索引 → 每来一帧心跳
// （桩端约 10 秒一次）就全表扫一遍 piles。桩数量上百后，
// 网关的查询会把单连接 SQLite 池占满，API 全面卡顿。
//
// 现在 piles.device_no14 是物化列（由触发器自动维护）并建了索引，
// 这里做两次等值匹配，都能走索引。
func (g *Gateway) resolvePile(no string) (string, error) {
	if no == "" {
		return "", errors.New("invalid BCD device number")
	}
	var deviceNo string
	if g.dev14Col {
		// 新桩 14 位直接匹配；历史 14~16 位桩号按低 14 位匹配（走 device_no14 索引）。
		err := g.DB.QueryRow(`SELECT device_no FROM piles WHERE device_no=? OR device_no14=? LIMIT 1`, no, no).Scan(&deviceNo)
		return deviceNo, err
	}
	// 回退路径：device_no14 列不存在（网关先于迁移启动）时用旧写法。
	err := g.DB.QueryRow(`SELECT device_no FROM piles WHERE device_no=? OR substr(device_no,-14)=? LIMIT 1`, no, no).Scan(&deviceNo)
	return deviceNo, err
}

// handleLogin 0x01 -> 0x02。登录成功消息体：桩编号 7B + 结果 1B(0x00 成功)。
// 登录同时把连接与桩号绑定，后续交易帧必须使用同一桩号。
//
// 0x01 登录帧的完整布局（协议 5.2）：
//
//	桩编号(7) + 桩类型(1) + 枪数(1) + 协议版本(1) + 程序版本(8 ASCII) +
//	网络类型(1) + SIM(10) + 运营商(1)
//
// 早期实现只取了桩编号，后面的桩类型/枪数/协议版本/程序版本全部丢弃。
// 结果是「哪台固件、几把枪、什么协议版本」在平台侧无从查证，
// 现场排查「某批次桩连不上」时只能让客户拍照片。
// 这里把协议版本与程序版本落库到 piles.firmware_version。
func (g *Gateway) handleLogin(dc *devConn, f Frame) {
	no := f.DeviceNo
	body := noToBCD(no, 7)
	if len(f.Body) < 7 {
		body = f.Body
	}
	deviceNo, err := g.resolvePile(no)
	if err != nil {
		// 桩号不存在：回 0x02 结果 0x01（登录失败）。
		// 协议 5.1 要求登录失败后桩端断开重试，平台这边也主动断开，
		// 否则桩会保持一条永远无法鉴权的空连接。
		g.log.Printf("login rejected: unknown pile %q from %s", no, dc.conn.RemoteAddr())
		_ = dc.write(0x02, f.Seq, append(append([]byte(nil), body...), 0x01))
		_ = dc.conn.Close()
		return
	}
	fw, protoVer, gunCount := parseLoginMeta(f.Body)
	_, _ = g.DB.Exec(`UPDATE piles SET status='online',last_seen_at=?,
		firmware_version=CASE WHEN ?<>'' THEN ? ELSE firmware_version END WHERE device_no=?`,
		nowStr(), fw, fw, deviceNo)
	dc.deviceNo = deviceNo
	g.mu.Lock()
	// 同一桩重连时，关闭旧连接，避免旧连接继续持有已失效的状态。
	if old, ok := g.conns[deviceNo]; ok && old != dc {
		_ = old.conn.Close()
	}
	g.conns[deviceNo] = dc
	g.mu.Unlock()
	_ = dc.write(0x02, f.Seq, append(append([]byte(nil), body...), 0x00))
	g.log.Printf("pile %s logged in from %s (protocol=0x%02X firmware=%q guns=%d)",
		deviceNo, dc.conn.RemoteAddr(), protoVer, fw, gunCount)
	g.flushPending(deviceNo)
}

// parseLoginMeta 解析 0x01 登录帧里的桩类型/枪数/协议版本/程序版本。
//
// 布局：桩编号(7) + 桩类型(1) + 枪数(1) + 协议版本(1) + 程序版本(8 ASCII)。
// 程序版本字段可能是空格结尾的 ASCII（如 "V1.6.03 "），这里去掉尾部空白。
func parseLoginMeta(body []byte) (firmware string, protoVer byte, gunCount int) {
	if len(body) < 18 {
		return "", 0, 0
	}
	gunCount = int(body[8])
	protoVer = body[9]
	firmware = strings.TrimSpace(string(body[10:18]))
	return firmware, protoVer, gunCount
}

// handleHeartbeat 0x03 -> 0x04。消息体：桩编号 7B + 枪号 1B + 枪状态 1B。
func (g *Gateway) handleHeartbeat(dc *devConn, f Frame) {
	no := f.DeviceNo
	deviceNo, err := g.resolvePile(no)
	if err != nil {
		return
	}
	// 连接绑定：心跳必须来自本连接登录的那台桩，否则任何客户端都能
	// 用别人的桩号把桩刷成 online，污染离线判定。
	if !g.boundToPile(dc, deviceNo, f.Cmd) {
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
	g.reply(dc, f, 0x04, body)
}

// handleModelCheck 0x05 -> 0x06。始终告知模型不一致，让桩发起 0x09 拉取最新模型。
func (g *Gateway) handleModelCheck(dc *devConn, f Frame) {
	if !g.boundToPile(dc, f.DeviceNo, f.Cmd) {
		return
	}
	body := append([]byte(nil), noToBCD(f.DeviceNo, 7)...)
	body = append(body, 0x01, 0x00, 0x01) // 模型编号 0100 + 结果 0x01（不一致）
	g.reply(dc, f, 0x06, body)
}

// handleModelRequest 0x09 -> 0x0A：按场站资费生成 48 个半小时费率段并下发，含计损比例。
func (g *Gateway) handleModelRequest(dc *devConn, f Frame) {
	deviceNo, err := g.resolvePile(f.DeviceNo)
	if err != nil {
		return
	}
	if !g.boundToPile(dc, deviceNo, f.Cmd) {
		return
	}
	model, err := g.tariffModel(deviceNo)
	if err != nil {
		g.log.Printf("tariff model for %s: %v", deviceNo, err)
		return
	}
	g.reply(dc, f, 0x0A, model)
	g.log.Printf("tariff model sent to %s (%d bytes)", deviceNo, len(model))
}

// orderRef 是网关侧定位到的一笔在充订单。
type orderRef struct {
	ID       int64
	GunID    int64
	EnergyWh int64
	StartAt  string
	Status   string
}

// maxSessionPowerW 单笔充电可接受的最大功率上限（瓦）。
// 主流直流快充最大 360kW，取 400kW 留余量；用于挡住伪造的超大电量。
const maxSessionPowerW = 400_000

// maxEnergyToleranceWh 电量合理性校验的固定容差（Wh）。
// 桩端与平台采样时刻存在偏差，且桩端可能在平台建单前已开始计量。
const maxEnergyToleranceWh = 50_000

// maxOrderEnergyWh 单笔订单的电量绝对上限（Wh），即 2000 kWh。
// 即使速率校验被绕过，也不可能把电表写成 0xFFFFFFFF 那种荒谬值。
const maxOrderEnergyWh = 2_000_000

// plausibleEnergy 校验上送电量是否合理：
//  1. 不小于订单已记录的电量（本次充电的累计电量单调不减）；
//  2. 不超过单笔订单绝对上限；
//  3. 增量不超过「已充电时长 × 最大功率 + 容差」，挡住短时间内暴涨的伪造值。
func plausibleEnergy(prevWh, newWh int64, startAt string) bool {
	if newWh < prevWh {
		return false
	}
	if newWh > maxOrderEnergyWh {
		return false
	}
	if newWh == prevWh {
		return true
	}
	elapsed := time.Since(parseTime(startAt))
	if elapsed < 0 {
		elapsed = 0
	}
	limit := int64(float64(elapsed.Seconds())*maxSessionPowerW/1000) + maxEnergyToleranceWh
	return newWh-prevWh <= limit
}

func parseTime(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Now()
}

// settledMatchWindow 是「已结算订单仍可被 0x3B 补送命中」的时间窗口。
// 协议 5.1 要求桩端在恢复联网后补送离线期间保存的交易记录；这段时间里
// 订单可能已被结算超时流程置为 settled。窗口取 7 天，覆盖常见的长时间断网。
const settledMatchWindow = 7 * 24 * time.Hour

// matchOrder 定位 0x13/0x3B 报文对应的在充订单。
//
// 交易流水号由平台产生（0x34 启机命令下发），桩端在 0x13/0x3B 中原样回传，
// 因此它天然把一笔交易绑定到一笔具体订单，是防止「伪造他人订单电量」的关键。
// 绑定规则：
//   - 平台已下发流水号（orders.trade_no 非空）时，桩端回传的流水号必须完全一致，
//     否则判定为过期/伪造交易，拒绝；
//   - 平台未下发流水号（桩端自行启动，例如卡鉴权）时，才退化为「该枪上唯一一笔在充订单」；
//   - 该枪存在多笔在充订单且无法用流水号唯一命中时，直接拒绝，避免张冠李戴。
//
// allowSettled 为真时额外匹配近期已结算的订单：协议要求桩端补送离线账单，
// 此时订单往往已被结算超时流程结掉，若匹配不到就回 0x01（非法账单），
// 而协议规定该结果会终止桩端重传 —— 账单永久滞留桩上，用户被少计费。
func (g *Gateway) matchOrder(flow, deviceNo string, gunNo int, allowSettled bool) (orderRef, error) {
	var gunID int64
	if err := g.DB.QueryRow(`SELECT g.id FROM guns g JOIN piles p ON p.id=g.pile_id
		WHERE p.device_no=? AND g.gun_no=?`, deviceNo, gunNo).Scan(&gunID); err != nil {
		return orderRef{}, err
	}
	where := `status IN ('charging','pending_settle')`
	args := []any{}
	if allowSettled {
		where = `(status IN ('charging','pending_settle') OR (status='settled' AND end_at<>'' AND end_at>=?))`
		args = append(args, clock.Format2(clock.Now().Add(-settledMatchWindow)))
	}
	args = append(args, gunID)
	rows, err := g.DB.Query(`SELECT id,gun_id,energy_wh,start_at,trade_no,status FROM orders
		WHERE `+where+` AND gun_id=? ORDER BY id DESC LIMIT 5`, args...)
	if err != nil {
		return orderRef{}, err
	}
	defer rows.Close()
	var list []orderRef
	var tradeNos []string
	for rows.Next() {
		var r orderRef
		var tradeNo string
		if rows.Scan(&r.ID, &r.GunID, &r.EnergyWh, &r.StartAt, &tradeNo, &r.Status) == nil {
			list = append(list, r)
			tradeNos = append(tradeNos, tradeNo)
		}
	}
	if err = rows.Err(); err != nil {
		return orderRef{}, err
	}
	if len(list) == 0 {
		return orderRef{}, errors.New("no active order for gun")
	}
	// 有多笔候选订单时，只接受流水号唯一命中的那一笔。
	// 在充订单优先于已结算订单：同一笔交易若既命中在充单又命中已结算单，
	// 说明是同一笔的重复上报，应更新在充单。
	if len(list) > 1 {
		var settledHit *orderRef
		for i, r := range list {
			if tradeNos[i] != "" && flow != "" && tradeNos[i] == flow {
				if r.Status != "settled" {
					return r, nil
				}
				if settledHit == nil {
					hit := r
					settledHit = &hit
				}
			}
		}
		if settledHit != nil {
			return *settledHit, nil
		}
		return orderRef{}, errors.New("multiple active orders and flow number did not match")
	}
	r, tradeNo := list[0], tradeNos[0]
	if tradeNo != "" {
		// 平台已下发流水号，桩端必须原样回传。
		if flow == "" || tradeNo != flow {
			return orderRef{}, fmt.Errorf("flow number mismatch: want %s got %s", tradeNo, flow)
		}
		return r, nil
	}
	// 平台未下发流水号（桩端自行启动），只能按唯一在充订单匹配。
	g.log.Printf("order %d matched without flow number (pile=%s gun=%d flow=%q)", r.ID, deviceNo, gunNo, flow)
	return r, nil
}

// handleTelemetry 0x13：交易流水号16B + 桩编号7B + 枪号1B + 状态1B + 归位1B + 插枪1B +
// 输出电压2B + 输出电流2B + 枪线温度1B + 枪线编码8B + SOC1B + 电池温度1B +
// 累计充电时间2B + 剩余时间2B + 充电度数4B(0.0001度) + 计损充电度数4B +
// 已充金额4B + 硬件故障2B = 60 字节。
//
// 字段偏移见 fields.go 的 tel* 常量。
func (g *Gateway) handleTelemetry(dc *devConn, f Frame) {
	b := f.Body
	if len(b) < telemetryBodyLen {
		return
	}
	// 0x13 的桩号位于流水号之后（偏移 16），不是帧首，不能用 f.DeviceNo。
	reportNo := bcdToNo(b[txFlowLen : txFlowLen+txPileLen])
	deviceNo, err := g.resolvePile(reportNo)
	if err != nil {
		return
	}
	// 连接绑定：报文桩号必须与本连接登录的桩一致。
	// 协议无设备密钥，登录本身不构成强认证，但这条约束能挡住
	// 「用一个连接冒用其它桩号」的写入。
	if dc.deviceNo == "" || dc.deviceNo != deviceNo {
		g.log.Printf("telemetry rejected: pile %s != connection pile %s", deviceNo, dc.deviceNo)
		return
	}
	gunNo := byteFromBCD(b[telGunOff])
	if gunNo <= 0 {
		// 枪号非法（0 或非法 BCD）。这里必须拒收而不是改写成 1 号枪 ——
		// 改写会把本枪的电量记到 1 号枪的订单上，造成张冠李戴的计费错误。
		g.log.Printf("telemetry rejected: invalid gun number (pile=%s raw=0x%02X)", deviceNo, b[telGunOff])
		return
	}
	flow := bcdToNo(b[txFlowOff : txFlowOff+txFlowLen])
	order, err := g.matchOrder(flow, deviceNo, gunNo, false)
	if err != nil {
		g.log.Printf("telemetry rejected: no matching order (pile=%s gun=%d flow=%q): %v", deviceNo, gunNo, flow, err)
		return
	}
	// 表计电量（kWh×10000）转 Wh：0.0001 kWh = 0.1 Wh。损耗由平台统一计算，不用桩端计损值。
	energyWh := int64(leUint32(b[telEnergyOff:telEnergyOff+4]) / 10)
	if !plausibleEnergy(order.EnergyWh, energyWh, order.StartAt) {
		g.log.Printf("telemetry rejected: implausible energy order=%d prev=%d new=%d", order.ID, order.EnergyWh, energyWh)
		return
	}
	at := nowStr()
	_, _ = g.DB.Exec(`UPDATE orders SET energy_wh=?,last_report_at=? WHERE id=?`, energyWh, at, order.ID)
	_, _ = g.DB.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(?,?,?)`, order.ID, at, energyWh)
	// 其余诊断字段早期全部丢弃，现场无法判断桩端为何停充、SOC 与电流是否正常。
	// 这里解析并记录到日志，供与桩端对账与故障排查使用。
	gunStatus := b[telStatusOff]
	plugged := b[telPlugOff]
	voltage := leUint16(b[telVoltOff : telVoltOff+2])
	current := leUint16(b[telCurrentOff : telCurrentOff+2])
	soc := b[telSOCOff]
	fault := leUint16(b[telFaultOff : telFaultOff+2])
	paidAmount := leUint32(b[telPaidOff : telPaidOff+4])

	// 枪状态与故障码落库（B 段：枪状态接设备上报）。
	//
	// 早期这些字段只写日志，导致：
	//   - 运维在后台看到的枪状态永远是平台自己记的 idle/charging，
	//     桩端明明报了「枪故障/离线/未插好」，后台却显示正常；
	//   - 故障码丢失，现场只能靠翻容器日志找那行 diag。
	// 现在把桩端原始状态字节与故障码写进 guns 表，
	// 同时把故障码记到订单上（便于事后按单统计哪把枪爱坏）。
	g.recordGunTelemetry(deviceNo, gunNo, gunStatus, fault, at)
	if fault != 0 {
		_, _ = g.DB.Exec(`UPDATE orders SET gun_fault_code=? WHERE id=? AND gun_fault_code=''`,
			hexByte(byte(fault&0xFF)), order.ID)
	}

	if fault != 0 || gunStatus != gunStatusCharging {
		// 状态非「充电中」或存在硬件故障位时才记录，正常高频上报不刷日志。
		g.log.Printf("telemetry diag: order=%d pile=%s gun=%d status=0x%02X plug=0x%02X "+
			"volt=%dV curr=%dA soc=%d%% paid=%d fault=0x%04X",
			order.ID, deviceNo, gunNo, gunStatus, plugged, voltage, current, soc, paidAmount, fault)
	}
}

// recordGunTelemetry 把桩端上报的枪状态与故障码写入 guns / piles。
//
// 枪状态字节的语义由桩固件定义，平台不猜 —— 只做原样留痕。
// 故障码非 0 时同时累加桩的故障次数并扣减健康度，
// 让「哪台桩在反复报错」在桩列表里一眼可见。
//
// 业务状态（guns.status）同步为 fault：
// 早期枪状态只有 idle/charging 两态，桩端报了硬件故障，
// 后台仍显示「正常充电」，运维根本不知道这把枪已经坏了。
// 这里把故障显式反映到业务状态上。
func (g *Gateway) recordGunTelemetry(deviceNo string, gunNo int, gunStatus byte, fault uint16, at string) {
	// 业务状态：有故障 → fault；桩端报非充电状态 → idle；否则保持不变
	// （保持不变是因为枪是否「在充电」由订单决定，桩端一帧心跳不该推翻它）。
	bizStatus := ""
	switch {
	case fault != 0:
		bizStatus = "fault"
	case gunStatus != gunStatusCharging:
		bizStatus = "idle"
	}
	if _, err := g.DB.Exec(`UPDATE guns SET device_status=?,fault_code=?,last_report_at=?,
		status=CASE WHEN ?<>'' THEN ? ELSE status END
		WHERE id=(SELECT g.id FROM guns g JOIN piles p ON p.id=g.pile_id
			WHERE p.device_no=? AND g.gun_no=?)`,
		hexByte(gunStatus), hexByte(byte(fault&0xFF)), at,
		bizStatus, bizStatus, deviceNo, gunNo); err != nil {
		g.log.Printf("record gun telemetry for %s gun %d failed: %v", deviceNo, gunNo, err)
	}
	if fault == 0 {
		return
	}
	// 桩健康度：每次故障扣 5 分，下限 0。健康度恢复到 100 需要运维确认后手动重置。
	if _, err := g.DB.Exec(`UPDATE piles SET fault_count=fault_count+1,health=MAX(0,health-5),
		fault_note=? WHERE device_no=?`, "枪"+strconv.Itoa(gunNo)+" 故障码 "+hexByte(byte(fault&0xFF)), deviceNo); err != nil {
		g.log.Printf("record pile fault for %s failed: %v", deviceNo, err)
	}
}

// handleTransaction 0x3B -> 0x40：交易记录确认。
// 云快充 V1.6 字段布局（body 偏移，均为 0.0001 度）：总电量(表计) 在 112..116，
// 计损总电量在 116..120。协议要求平台用「表计电量」更新 energy_wh，
// 损耗由平台按场站 loss_percent 统一叠加，桩端计损值不得重复计入。
//
// 0x40 应答体 = 交易流水号(16B) + 确认结果(1B)，0x00 上传成功 / 0x01 非法账单。
//
// 协议 8.7 的真实语义：0x40 只是「平台收到报文」的传输层确认，不代表结算成功；
// 桩端未收到 0x40 时每 30 秒重试、最多 3 次；收到 0x01（非法账单）同样终止重传。
// 因此平台必须先完成业务校验、且落库成功，才回 0x00；
// 校验不过或落库失败一律回 0x01，宁可让账单留在桩上等待补送，
// 也不能「回成功但平台没记录」——那会让这笔充电凭空消失。
func (g *Gateway) handleTransaction(dc *devConn, f Frame) {
	b := f.Body
	if len(b) < txBodyMin {
		return
	}
	ack := func(result byte) {
		body := append(append([]byte(nil), b[:txFlowLen]...), result)
		g.reply(dc, f, 0x40, body)
	}
	// 0x3B 的桩号在流水号之后（偏移 16），不是帧首，不能用 f.DeviceNo。
	reportNo := bcdToNo(b[txFlowLen : txFlowLen+txPileLen])
	deviceNo, err := g.resolvePile(reportNo)
	if err != nil {
		g.log.Printf("transaction rejected: unknown pile %q", reportNo)
		ack(0x01)
		return
	}
	if dc.deviceNo == "" || dc.deviceNo != deviceNo {
		g.log.Printf("transaction rejected: pile %s != connection pile %s", deviceNo, dc.deviceNo)
		ack(0x01)
		return
	}
	gunNo := byteFromBCD(b[txGunOff])
	if gunNo <= 0 {
		g.log.Printf("transaction rejected: invalid gun number (pile=%s raw=0x%02X)", deviceNo, b[txGunOff])
		ack(0x01)
		return
	}
	flow := bcdToNo(b[txFlowOff : txFlowOff+txFlowLen])
	// allowSettled=true：桩端恢复联网后会补送离线期间保存的交易记录（协议 5.1），
	// 此时订单往往已被结算超时流程结掉，必须能匹配上，否则账单永久滞留。
	order, err := g.matchOrder(flow, deviceNo, gunNo, true)
	if err != nil {
		g.log.Printf("transaction rejected: no matching order (pile=%s gun=%d flow=%q): %v", deviceNo, gunNo, flow, err)
		ack(0x01)
		return
	}
	energyWh := int64(leUint32(b[txTotalEnergy:txTotalEnergy+4]) / 10) // 表计总电量；损耗由平台统一计算

	// 已结算订单的重复/补送报文：按幂等处理。
	// 必须在 plausibleEnergy 之前判断！
	// 桩端恢复联网后补送的离线账单，终值可能低于平台账面（表计回退、口径差异、
	// 或平台此前按最后遥测超时结算的值偏高）。这类报文若先落到电量合理性校验，
	// 会被「电量单调不减」判为不可信 → ack(0x01) → 桩端认为账单未被受理而永久滞留，
	// 反复重传。已结算订单的资金已落定、不会再改账，补送只用于人工对账，
	// 所以无论电量是否一致都必须回 0x00 让桩端释放本地账单；不一致的落异常表。
	if order.Status == "settled" {
		if order.EnergyWh == energyWh {
			g.log.Printf("transaction duplicate: order=%d already settled with same energy=%dWh", order.ID, energyWh)
		} else {
			g.log.Printf("ANOMALY: settled order=%d energy mismatch booked=%dWh reported=%dWh pile=%s gun=%d",
				order.ID, order.EnergyWh, energyWh, deviceNo, gunNo)
			g.recordAnomaly(order.ID, deviceNo, "settled_order_energy_mismatch", energyWh, order.EnergyWh)
		}
		ack(0x00)
		return
	}

	// 未在结算的订单才做电量合理性校验：挡住伪造/暴涨的电量写入账面。
	if !plausibleEnergy(order.EnergyWh, energyWh, order.StartAt) {
		g.log.Printf("transaction rejected: implausible energy order=%d prev=%d new=%d", order.ID, order.EnergyWh, energyWh)
		ack(0x01)
		return
	}
	at := nowStr()

	// 落库与回执必须原子：更新订单电量、写入电量快照，两条写同事务提交，
	// 提交成功后才回 0x40「上传成功」。早期实现两条 Exec 各自自动提交、
	// 错误被丢弃且无条件回成功 —— 桩端收到成功即删除本地账单，
	// 平台这边却没有记录，这笔充电凭空消失且无人发现。
	tx, err := g.DB.Begin()
	if err != nil {
		g.log.Printf("transaction rejected: begin tx for order %d: %v", order.ID, err)
		ack(0x01)
		return
	}
	defer func() { _ = tx.Rollback() }()
	// energy_final=1：本次上报的电量是桩端确认的终值，结算调度可据此立即结算。
	//
	// 早期实现只把订单转成 pending_settle，等 settlement_timeout_hours（默认 24 小时）
	// 才由调度器结算。后果是用户刚充完电，钱一直不扣、预扣冻结额一直占着，
	// 而「存在未闭合订单」又会挡住退款 —— 用户被卡住一整天。
	//
	// 这里把「桩端已确认终值」这一事实显式落库：只有拿到权威终值才立即结算，
	// 避免用未确认的遥测读数结算（用户手动停止时 0x3B 还没到，电量仍在变）。
	if _, err = tx.Exec(`UPDATE orders SET energy_wh=?,end_at=?,status='pending_settle',energy_final=1 WHERE id=?`, energyWh, at, order.ID); err != nil {
		g.log.Printf("transaction rejected: update order %d: %v", order.ID, err)
		ack(0x01)
		return
	}
	if _, err = tx.Exec(`INSERT INTO energy_snapshots(order_id,at,cumulative_wh) VALUES(?,?,?)`, order.ID, at, energyWh); err != nil {
		g.log.Printf("transaction rejected: snapshot order %d: %v", order.ID, err)
		ack(0x01)
		return
	}
	// 收口枪状态与预约单。
	//
	// 早期实现只更新了订单，枪一直停在「充电中」。而业务侧的 gunBusy 是按
	// 「该枪有 charging 订单」判忙的 —— 订单已结束、枪却永远显示占用，
	// 这把枪再也预约不了、也启动不了（停止接口也因为找不到 charging 订单而 404）。
	// 必须与订单更新同事务：订单结束与枪释放要么都成功，要么都不做。
	if _, err = tx.Exec(`UPDATE guns SET status='idle' WHERE id=?`, order.GunID); err != nil {
		g.log.Printf("transaction rejected: release gun %d for order %d: %v", order.GunID, order.ID, err)
		ack(0x01)
		return
	}
	if _, err = tx.Exec(`UPDATE reservations SET status='completed',closed_at=? WHERE gun_id=? AND status='active'`, at, order.GunID); err != nil {
		g.log.Printf("transaction rejected: close reservation for gun %d: %v", order.GunID, err)
		ack(0x01)
		return
	}
	if err = tx.Commit(); err != nil {
		g.log.Printf("transaction rejected: commit order %d: %v", order.ID, err)
		ack(0x01)
		return
	}
	ack(0x00)
	// 桩端上报的消费金额、交易标识、停止原因早期全部丢弃，
	// 现场出现「桩屏金额与平台账单不一致」时没有任何可比对的数据。
	// 这里解析出来**落库**（orders.pile_amount_cents / stop_reason），
	// 供人工对账；金额单位按协议为 0.0001 元。
	pileAmount := leUint32(b[txAmountOff : txAmountOff+4])
	tradeFlag := b[txTradeFlag]
	stopReason := b[txStopReason]
	// 桩端金额（0.0001 元）转分：0.0001 元 = 0.01 分。
	pileAmountCents := int64(pileAmount / 100)
	if _, uerr := g.DB.Exec(`UPDATE orders SET pile_amount_cents=?,stop_reason=? WHERE id=?`,
		pileAmountCents, stopReasonText(stopReason), order.ID); uerr != nil {
		// 这里不能因为落库失败就拒收账单：账单的电量已经落库了，
		// 回 0x01 会让桩端重传 3 次然后放弃，用户被少计费。
		// 金额只用于对账，不是结算依据，丢了不影响钱。
		g.log.Printf("transaction amount persist failed for order %d: %v", order.ID, uerr)
	}
	g.log.Printf("transaction accepted: order=%d pile=%s gun=%d energy=%dWh "+
		"pileAmount=%d(0.0001元) tradeFlag=0x%02X(%s) stopReason=0x%02X(%s)",
		order.ID, deviceNo, gunNo, energyWh, pileAmount, tradeFlag, tradeFlagText(tradeFlag),
		stopReason, stopReasonText(stopReason))
}

// recordAnomaly 记录「平台账面与桩端上报不一致」的异常，供人工对账。
// 早期这类差异只写 stdout，容器重启或日志轮转后即丢失，
// 现场最常见的「桩屏 35.00 元、平台账单 33.20 元」没有任何可比对的数据。
//
// 用 INSERT OR IGNORE：同一笔差异桩端可能重传多次（v7 迁移建了业务键唯一索引），
// 重复上报不该刷屏异常表，也不该因为唯一约束冲突往日志里刷错误。
func (g *Gateway) recordAnomaly(orderID int64, deviceNo, reason string, reportedWh, bookedWh int64) {
	if _, err := g.DB.Exec(`INSERT OR IGNORE INTO order_anomalies(order_id,device_no,reason,reported_wh,booked_wh,created_at)
		VALUES(?,?,?,?,?,?)`, orderID, deviceNo, reason, reportedWh, bookedWh, nowStr()); err != nil {
		g.log.Printf("record anomaly for order %d failed: %v", orderID, err)
	}
}

// commandResult 解析应答帧里的「结果码 + 原因码」。
//
// 云快充 V1.6 各应答帧的结果码位置并不统一：
//   - 0x33 启机回复：流水号(16) + 桩号(7) + 枪号(1) + 结果(1) + 原因(1) → 偏移 24
//   - 0x35 停机回复：桩号(7) + 枪号(1) + 结果(1) + 原因(1)              → 偏移 8
//   - 0x57 计费模型应答：桩号(7) + 结果(1)                              → 偏移 7
//   - 0x91 重启应答：桩号(7) + 结果(1)                                  → 偏移 7
//
// 早期实现完全不解析结果码，导致「启动失败」与「启动成功」在平台侧完全等价：
// 指令被标记为已确认，订单却永远停在 charging，用户看到钱在扣、电没充。
func commandResult(cmd byte, body []byte) (result byte, reason byte, ok bool) {
	var off int
	switch cmd {
	case 0x33:
		off = 24
	case 0x35:
		off = 8
	case 0x57, 0x91:
		off = 7
	default:
		return 0, 0, false
	}
	if len(body) <= off {
		return 0, 0, false
	}
	result = body[off]
	if len(body) > off+1 {
		reason = body[off+1]
	}
	return result, reason, true
}

// resultOK 判断应答帧里的结果码是否表示「桩端执行成功」。
//
// 云快充 V1.6 的结果码极性逐帧不同，不能用统一的「非 0 即失败」：
//
//	0x33 远程启机回复 / 0x35 远程停机回复（协议 8.4 / 8.6）：
//	  启动结果 BCD 1B —— 0x00 失败 / 0x01 成功
//	  失败原因 BIN 1B —— 0x00 无 / 0x01 编号不匹配 / 0x02 枪已在充电 /
//	                       0x03 设备故障 / 0x04 设备离线 / 0x05 未插枪
//	0x02 登录应答 / 0x40 交易记录确认 / 0x57 计费模型应答 / 0x91 重启应答：
//	  0x00 成功
//
// 早期实现统一按「非 0 即失败」处理，对 0x33/0x35 恰好判反，后果是双向的：
//   - 启动成功(0x01) 被判失败 → 离线补发路径误杀正在充电的订单，电量永不入账；
//   - 启动失败(0x00) 被判成功 → 订单永远停在 charging，枪永久占用，余额长期挂起。
func resultOK(cmd byte, result byte) bool {
	switch cmd {
	case 0x33, 0x35:
		return result == 0x01
	default:
		return result == 0x00
	}
}

// replyFlow 从应答帧里取出交易流水号。0x33 带流水号，其余应答帧不带。
func replyFlow(cmd byte, body []byte) string {
	if cmd != 0x33 || len(body) < 16 {
		return ""
	}
	return bcdToNo(body[:16])
}

func (g *Gateway) ackDeviceCommand(dc *devConn, f Frame, command string) {
	// 0x33 启机回复的消息体 = 流水号(16B) + 桩号(7B, 偏移16) + 枪号 + 结果 + 原因。
	// 其他应答（0x35/0x57/0x91）桩号在帧首。取错会让 START 指令永不确认、反复补发。
	deviceNo := f.DeviceNo
	if strings.ToUpper(command) == "START" && len(f.Body) >= 23 {
		deviceNo = bcdToNo(f.Body[16:23])
	}
	if deviceNo == "" {
		return
	}
	// 连接绑定：应答必须来自本连接登录的那台桩。
	// 协议无设备密钥，若缺这道校验，任何能连到 35447 的客户端都能用他人桩号
	// 发一帧 0x33，把该桩该枪正在充电的订单置为 stopped（远程 DoS），
	// 受害用户随后上报的电量会被全部拒收，电量与钱一起消失。
	if !g.boundToPile(dc, deviceNo, f.Cmd) {
		return
	}
	// 结果码极性逐帧不同，见 resultOK。
	status := "acked"
	result, reason, hasResult := commandResult(f.Cmd, f.Body)
	if hasResult && !resultOK(f.Cmd, result) {
		status = "failed"
	}
	// 注意：SQLite 的 UPDATE 不支持「ORDER BY ... LIMIT」直接跟在 WHERE 之后
	// （modernc/sqlite 未启用 UPDATE_DELETE_LIMIT 扩展），直接写会报语法错误，
	// 而错误一旦被吞掉，指令就会永远停在 sent 状态、无法确认也不会重发。
	// 这里用子查询选出目标 id，再按主键更新。
	//
	// 0x33 带交易流水号，用它精确匹配对应的那条 START；
	// 否则同一桩同一枪有两笔启机时，迟到的旧应答会把新指令误标成已确认，
	// 旧指令则永远停在 sent 既不重发也不超时。
	flow := replyFlow(f.Cmd, f.Body)
	cond := `device_no=? AND command=? AND status IN ('pending','sent')`
	args := []any{deviceNo, strings.ToUpper(command)}
	if flow != "" {
		// 优先精确匹配 trade_no；兼容升级前遗留的 trade_no 为空的指令记录。
		cond += ` AND (trade_no=? OR trade_no='')`
		args = append(args, flow)
	}
	// 注意：SQLite 的 UPDATE 不支持「ORDER BY ... LIMIT」直接跟在 WHERE 之后
	// （modernc/sqlite 未启用 UPDATE_DELETE_LIMIT 扩展），直接写会报语法错误，
	// 而错误一旦被吞掉，指令就会永远停在 sent 状态、无法确认也不会重发。
	// 这里分两步：先选出目标 id，再按主键更新。
	var cmdID int64
	q := `SELECT id FROM device_commands WHERE ` + cond +
		` ORDER BY (CASE WHEN trade_no=? THEN 0 ELSE 1 END), id DESC LIMIT 1`
	if err := g.DB.QueryRow(q, append(args, flow)...).Scan(&cmdID); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			g.log.Printf("ack %s for %s lookup failed: %v", command, deviceNo, err)
		}
		return
	}
	if _, err := g.DB.Exec(`UPDATE device_commands SET status=?,acked_at=? WHERE id=?`, status, nowStr(), cmdID); err != nil {
		g.log.Printf("ack %s for %s failed: %v", command, deviceNo, err)
		return
	}
	if status == "failed" {
		g.log.Printf("command %s FAILED by pile %s (result=0x%02X reason=0x%02X)", command, deviceNo, result, reason)
		g.failStartedOrder(f, deviceNo)
	} else {
		g.log.Printf("command %s acked by pile %s", command, deviceNo)
	}
}

// failStartedOrder 处理桩端「启机失败」：把平台已建但实际未开始充电的订单关闭，
// 枪状态回置为空闲。否则订单永远停在 charging，用户余额被挂起却无电可充。
func (g *Gateway) failStartedOrder(f Frame, deviceNo string) {
	// 结果码位于偏移 24，需要至少 25 字节。
	if f.Cmd != 0x33 || len(f.Body) < 25 {
		return
	}
	flow := bcdToNo(f.Body[:16])
	gunNo := byteFromBCD(f.Body[23])
	var orderID int64
	err := g.DB.QueryRow(`SELECT id FROM orders WHERE trade_no=? AND status='charging'`, flow).Scan(&orderID)
	if err != nil {
		// 平台尚未下发流水号时，按枪位兜底匹配该桩该枪唯一在充订单。
		err = g.DB.QueryRow(`SELECT o.id FROM orders o JOIN guns g ON g.id=o.gun_id JOIN piles p ON p.id=g.pile_id
			WHERE p.device_no=? AND g.gun_no=? AND o.status='charging' ORDER BY o.id DESC LIMIT 1`, deviceNo, gunNo).Scan(&orderID)
		if err != nil {
			return
		}
	}
	_, _ = g.DB.Exec(`UPDATE orders SET status='stopped',end_at=? WHERE id=? AND status='charging'`, nowStr(), orderID)
	_, _ = g.DB.Exec(`UPDATE guns SET status='idle' WHERE id=(
		SELECT gun_id FROM orders WHERE id=?) AND status='charging'`, orderID)
	g.log.Printf("order %d closed: pile %s refused to start (result=0x%02X)", orderID, deviceNo, f.Body[24])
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
	// rateByName 是协议 0x0A 的四档费率表（尖/峰/平/谷），每个名称只能承载
	// 一个价格 —— 这是协议本身的限制（费率号 0~3 只能映射到四档）。
	rateByName := map[string]tariffPeriod{
		"尖": {name: "尖", price: defPrice, service: defService},
		"峰": {name: "峰", price: defPrice, service: defService},
		"平": {name: "平", price: defPrice, service: defService},
		"谷": {name: "谷", price: defPrice, service: defService},
	}
	// segPeriods 保留全部时段（含同名多段），供 48 段费率号按时间映射使用。
	// 早期实现用 map 按名称索引，同名时段互相覆盖，导致第一段的时间范围整个丢失，
	// 桩屏把那段显示成默认平段价，与平台按时间匹配算出的账单对不上（钱款争议）。
	// 平台侧 calcCharge 用的是 slice，两边必须保持一致。
	var segPeriods []tariffPeriod
	rows, err := g.DB.Query(`SELECT period_name,start_time,end_time,price_cents_per_kwh,service_fee_cents_per_kwh
		FROM station_tariffs WHERE station_id=? AND enabled=1 ORDER BY id`, stationID)
	if err == nil {
		for rows.Next() {
			var p tariffPeriod
			if rows.Scan(&p.name, &p.start, &p.end, &p.price, &p.service) == nil {
				segPeriods = append(segPeriods, p)
				if old, ok := rateByName[p.name]; ok && (old.price != p.price || old.service != p.service) {
					// 配置入口已禁止同名不同价，这里出现说明是旧库遗留脏数据。
					// 协议只能下发一档费率，桩屏价会与平台账单不一致，需尽快修正场站资费。
					g.log.Printf("pile %s station %d: duplicated period %q with different price (%d/%d -> %d/%d), "+
						"protocol can only carry one rate per name", deviceNo, stationID, p.name,
						old.price, old.service, p.price, p.service)
				}
				rateByName[p.name] = p
			}
		}
		rows.Close()
	}

	out := append([]byte(nil), noToBCD(deviceNo, 7)...)
	out = append(out, 0x01, 0x00) // 计费模型编号固定 0100
	for _, name := range []string{"尖", "峰", "平", "谷"} {
		p := rateByName[name]
		out = append(out, putLE32(uint32(p.price*1000))...)
		out = append(out, putLE32(uint32(p.service*1000))...)
	}
	// 计损比例：云快充 V1.6 名词解释明确「目前平台不支持计损功能，计损比例置 0」。
	// 损耗是平台侧计费策略（settleOrder 按 loss_percent 叠加），若下发非零，
	// 桩端会上送已放大的计损电量，造成双重放大。故此处固定置 0，符合协议。
	_ = loss // 保留变量以维持查询字段结构；设备侧不使用计损
	out = append(out, 0x00)

	for i := 0; i < 48; i++ { // 48 个半小时段，00:00 起
		code := byte(2) // 默认平段
		if mode == "tou" {
			if p := periodAtMin(i*30, segPeriods); p != "" {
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

// periodAtMin 返回指定分钟所属的时段名称；未命中返回 ""。
// 按 slice 顺序逐个匹配（配置已保证时段不重叠，故至多命中一个）。
func periodAtMin(minute int, periods []tariffPeriod) string {
	for _, p := range periods {
		if p.start == "" || p.end == "" {
			continue
		}
		s, e := hhmmMin(p.start), hhmmMin(p.end)
		// 与服务端 endBound 一致：XX:59 视为覆盖到该分钟结束（+1 分钟）。
		if e >= 0 && strings.HasSuffix(strings.TrimSpace(p.end), ":59") {
			e++
		}
		if s < 0 || e < 0 || s == e {
			continue
		}
		if e > s {
			if minute >= s && minute < e {
				return p.name
			}
		} else if minute >= s || minute < e { // 跨天
			return p.name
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
	if e1 != nil || e2 != nil || h < 0 || h > 24 || m < 0 || m > 59 {
		return -1
	}
	if h == 24 {
		if m != 0 {
			return -1 // 仅允许 24:00 表示全天结束
		}
		return 1440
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
//
// 指令必须「先落库、再下发」：
// 应答帧靠 device_commands 表关联到具体指令（0x33 还按交易流水号精确匹配）。
// 早期实现在线下发成功就直接 return、不落库，结果是所有应答帧都成了空操作 ——
// 「桩端拒绝启动」永远传不回平台，订单永远停在 charging、枪永久锁死、
// 用户余额长期挂起，而文档里描述的「启机失败时订单置 stopped」从未真正发生。
// commandTTL 返回指令的有效期。
//
// 桩不在线时指令会落库等它上线后补发。若不设有效期，几小时后恢复联网的桩
// 会执行用户早已离开车位时下的「启动」指令 —— 凭空开充并扣费。
// 各指令的有效期按「还合不合理」来定：
//   - START：用户正站在车位旁等充电，10 分钟内没送达就没意义了；
//   - STOP：断电/离线后需要桩恢复联网时补停，2 小时；
//   - 其它（计费模型下发、重启等）：1 小时。
func commandTTL(command string) time.Duration {
	switch strings.ToUpper(command) {
	case "START":
		return 10 * time.Minute
	case "STOP":
		return 2 * time.Hour
	default:
		return time.Hour
	}
}

func (g *Gateway) SendCommand(deviceNo, gunCode, command, payload string) bool {
	if deviceNo == "" {
		return false
	}
	g.mu.Lock()
	conn := g.conns[deviceNo]
	g.mu.Unlock()
	// 序列号按连接分配（协议要求每连接从 0 递增），必须在拿到连接之后取。
	seq := uint16(0)
	if conn != nil {
		seq = conn.nextSeq()
	}
	body, err := g.commandBody(deviceNo, gunCode, command, payload, seq)
	if err != nil {
		g.log.Printf("build command %s: %v", command, err)
		return false
	}
	// 交易流水号（仅 START 携带）：写进指令记录，供 0x33 应答精确匹配到本条指令。
	tradeNo := ""
	if strings.ToUpper(command) == "START" && len(body) >= 16 {
		tradeNo = bcdToNo(body[:16])
	}
	res, err := g.DB.Exec(`INSERT INTO device_commands(device_no,gun_code,command,payload,trade_no,status,created_at,expires_at)
		VALUES(?,?,?,?,?,?,?,?)`, deviceNo, gunCode, strings.ToUpper(command), payload, tradeNo, "pending", nowStr(),
		clock.Format2(clock.Now().Add(commandTTL(command))))
	if err != nil {
		g.log.Printf("record command %s for %s failed: %v", command, deviceNo, err)
		return false
	}
	cmdID, _ := res.LastInsertId()
	if conn != nil {
		if err = conn.write(commandByte(command), seq, body); err == nil {
			_, _ = g.DB.Exec(`UPDATE device_commands SET status='sent',acked_at=? WHERE id=?`, nowStr(), cmdID)
			return true
		}
		g.log.Printf("send %s to %s failed: %v", command, deviceNo, err)
		g.mu.Lock()
		if g.conns[deviceNo] == conn {
			delete(g.conns, deviceNo)
		}
		g.mu.Unlock()
		// 指令已落库且状态仍是 pending，桩端下次登录时由 flushPending 补发。
	}
	return false
}

// accountBalanceCents 返回启机用户的**可用**余额（分），供 0x34 启机命令下发。
//
// 0x34 的「账户余额」字段早期恒为 0：桩屏上用户余额显示 0.00 元，
// 用户投诉「平台有余额、桩屏显示没钱」，而平台侧余额其实完全正常。
//
// 协议要求下发的余额单位是 0.0001 元，即 1 分 = 100 个单位。
// 这里下发「账面余额 - 已冻结」：冻结部分已经被别的在充订单预扣走，
// 下发账面余额会让桩屏显示用户有余额、实际却充不了电。
//
// 查不到订单或钱包时返回 0（与早期行为一致，桩端据 0 余额会拒绝启动，
// 这是安全的方向：宁可不启动，也不让用户以为能充却充不了）。
func (g *Gateway) accountBalanceCents(orderID int64) uint32 {
	if orderID <= 0 {
		return 0
	}
	var cents int64
	err := g.DB.QueryRow(`SELECT w.balance_cents - w.frozen_cents
		FROM orders o JOIN wallets w ON w.tenant_id=o.tenant_id AND w.tenant_user_id=o.tenant_user_id
		WHERE o.id=?`, orderID).Scan(&cents)
	if err != nil || cents < 0 {
		return 0
	}
	// 分 → 0.0001 元：1 分 = 100 单位。
	return uint32(cents * 100)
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
		body = append(body, putLE32(g.accountBalanceCents(orderID))...)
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
	// 先把过期指令标记为 expired，不再补发。
	// 早期实现里 pending 指令永久有效：用户早已离开车位时下的启机指令，
	// 会在桩几小时后恢复联网时被执行，凭空开充并扣费。
	expired, err := g.DB.Exec(`UPDATE device_commands SET status='expired'
		WHERE device_no=? AND status='pending' AND expires_at<>'' AND expires_at<?`, deviceNo, nowStr())
	if err == nil {
		if n, _ := expired.RowsAffected(); n > 0 {
			g.log.Printf("dropped %d expired command(s) for %s (not delivered in time)", n, deviceNo)
		}
	}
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
		seq := conn.nextSeq()
		body, err := g.commandBody(deviceNo, c.gun, c.name, c.payload, seq)
		if err != nil {
			continue
		}
		tradeNo := ""
		if strings.ToUpper(c.name) == "START" && len(body) >= 16 {
			tradeNo = bcdToNo(body[:16])
		}
		if err = conn.write(commandByte(c.name), seq, body); err != nil {
			g.log.Printf("flush %s to %s failed: %v", c.name, deviceNo, err)
			return
		}
		_, _ = g.DB.Exec(`UPDATE device_commands SET status='sent',acked_at=?,trade_no=? WHERE id=?`, nowStr(), tradeNo, c.id)
	}
}

func (g *Gateway) Logf(format string, args ...any) {
	g.log.Printf(fmt.Sprintf(format, args...))
}

// nowStr 返回当前时刻的落库字符串。
//
// 与 app 层同一套时间基准（internal/clock）：UTC + 固定 Z 格式。
// 早期这里用 time.Now().Format(time.RFC3339)，会带上运行环境的本地时区，
// 与 app 层写入的字符串格式不一致 —— 跨时区比较时字典序不等于时间序。
func nowStr() string {
	return clock.NowString()
}
