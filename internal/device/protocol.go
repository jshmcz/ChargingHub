package device

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// 云快充 V1.6 应用层报文帧格式：
//   0x68 | 数据长度(1) | 序列号(2,低字节在前) | 加密标志(1) | 帧类型(1) | 消息体(N) | CRC16(2,低字节在前)
// 其中「数据长度」= 序列号(2)+加密标志(1)+帧类型(1)+消息体(N) = 4+N。
// CRC 计算范围：从序列号域开始到消息体结束（即第 2 字节到倒数第 2 字节），
// 多项式 0xA001（Modbus 反转），初值 0xFFFF，低字节在前。
// BIN 码低位在前高位在后；桩编号/枪号为 BCD 码，7 字节 / 1 字节。

const (
	frameStart = 0x68
	noEncrypt  = 0x00
)

const (
	// maxDataLen 长度域上限：1 字节，但协议规定不得超过 200。
	maxDataLen = 200
	// frameHeaderLen 长度域覆盖的固定头长度：序列号(2) + 加密标志(1) + 帧类型(1)。
	frameHeaderLen = 4
	// maxBodyLen 消息体最大长度 = 长度域上限 - 固定头长度 = 196。
	// 早期实现误写为 195（把 CRC 也算进了长度域），白白少发 1 字节；
	// 且超长时静默截断，会让桩端收到一帧内容错误但 CRC 正确的报文。
	maxBodyLen = maxDataLen - frameHeaderLen
)

var (
	ErrInvalidFrame = errors.New("invalid frame")
	ErrBadCRC       = errors.New("crc mismatch")
	ErrEncrypted    = errors.New("encrypted frames are not supported")
	ErrFrameTooLong = errors.New("frame body exceeds protocol limit")
)

type Frame struct {
	Seq       uint16 // 序列号，应答帧沿用请求帧序号
	Encrypted byte   // 0x00 不加密，0x01 3DES
	Cmd       byte   // 帧类型标志
	Body      []byte // 消息体（含 BCD 桩编号等字段）
	DeviceNo  string // 从 Body 前 7 字节解析出的 14 位桩编号
}

// crc16 Modbus CRC16，多项式 0xA001，初值 0xFFFF。
func crc16(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&1 == 1 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// buildFrame 组装一帧标准报文。body 为完整消息体（含 BCD 桩编号等字段）。
// 消息体超长时返回错误而不是静默截断 —— 截断后 CRC 依然正确，
// 桩端会把它当成一帧内容错误的合法报文解析，比直接失败更难排查。
func buildFrame(cmd byte, seq uint16, body []byte) ([]byte, error) {
	if len(body) > maxBodyLen {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLong, len(body), maxBodyLen)
	}
	dataLen := frameHeaderLen + len(body)
	out := make([]byte, 0, 2+dataLen+2)
	out = append(out, frameStart, byte(dataLen))
	out = append(out, byte(seq&0xFF), byte(seq>>8)) // 低字节在前
	out = append(out, noEncrypt, cmd)
	out = append(out, body...)
	c := crc16(out[2:])
	out = append(out, byte(c&0xFF), byte(c>>8))
	return out, nil
}

// parseFrame 校验并解析一帧标准报文。
func parseFrame(raw []byte) (Frame, error) {
	if len(raw) < 8 || raw[0] != frameStart {
		return Frame{}, ErrInvalidFrame
	}
	dataLen := int(raw[1])
	// 长度域必须落在协议规定的区间内：至少能装下固定头，且不超过 200。
	if dataLen < frameHeaderLen || dataLen > maxDataLen {
		return Frame{}, ErrInvalidFrame
	}
	if len(raw) != 2+dataLen+2 {
		return Frame{}, ErrInvalidFrame
	}
	got := binary.LittleEndian.Uint16(raw[len(raw)-2:])
	if crc16(raw[2:len(raw)-2]) != got {
		return Frame{}, ErrBadCRC
	}
	seq := binary.LittleEndian.Uint16(raw[2:4])
	enc := raw[4]
	cmd := raw[5]
	body := append([]byte(nil), raw[6:len(raw)-2]...)
	f := Frame{Seq: seq, Encrypted: enc, Cmd: cmd, Body: body}
	if len(body) >= 7 {
		f.DeviceNo = bcdToNo(body[:7])
	}
	return f, nil
}

// bcdToNo 把 BCD 转成数字字符串；出现非 BCD 半字节返回空串。
func bcdToNo(b []byte) string {
	var sb strings.Builder
	for _, v := range b {
		if (v>>4) > 9 || (v&0x0F) > 9 {
			return ""
		}
		sb.WriteByte('0' + (v >> 4))
		sb.WriteByte('0' + (v & 0x0F))
	}
	return sb.String()
}

// noToBCD 把数字字符串右对齐转成指定字节数的 BCD，不足左侧补 0，超出截断。
func noToBCD(s string, size int) []byte {
	digits := digitsOnly(s)
	if len(digits) > size*2 {
		digits = digits[len(digits)-size*2:]
	}
	padded := strings.Repeat("0", size*2-len(digits)) + digits
	out := make([]byte, size)
	for i := 0; i < size; i++ {
		out[i] = (padded[i*2]-'0')<<4 | (padded[i*2+1] - '0')
	}
	return out
}

// leUint32 / leUint16 读取低位在前的 BIN 数值。
func leUint32(b []byte) uint32 {
	if len(b) < 4 {
		return 0
	}
	return binary.LittleEndian.Uint32(b[:4])
}

func leUint16(b []byte) uint16 {
	if len(b) < 2 {
		return 0
	}
	return binary.LittleEndian.Uint16(b[:2])
}

// putLE32 / putLE16 写入低位在前的 BIN 数值。
func putLE32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func putLE16(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

// bcdByte 把 0~99 编码为 1 字节 BCD。
func bcdByte(v int) byte {
	if v < 0 {
		v = 0
	}
	if v > 99 {
		v = 99
	}
	return byte(((v / 10) << 4) | (v % 10))
}

// byteFromBCD 把 1 字节 BCD 解码为 0~99。
func byteFromBCD(v byte) int {
	return int((v>>4)*10 + (v & 0x0F))
}

// cp56Time2a 把时间编码为 7 字节 CP56Time2a。
// 布局：毫秒低/高、分、时、日（低5位）|星期（高3位）、月、年（两位二进制）。
func cp56Time2a(t time.Time) []byte {
	t = t.Local()
	ms := t.Nanosecond() / 1e6
	weekday := int(t.Weekday())
	if weekday == 0 {
		weekday = 7
	}
	return []byte{
		byte(ms & 0xFF), byte(ms >> 8),
		byte(t.Minute() & 0x3F),
		byte(t.Hour() & 0x1F),
		byte(t.Day()&0x1F) | byte(weekday&0x07)<<5,
		byte(t.Month() & 0x0F),
		byte(t.Year() % 100),
	}
}

// parseCP56Time2a 解析 7 字节 CP56Time2a（年份两位按 2000+ 处理）。
func parseCP56Time2a(b []byte) (time.Time, error) {
	if len(b) < 7 {
		return time.Time{}, ErrInvalidFrame
	}
	ms := int(b[0]) | int(b[1])<<8
	min := int(b[2] & 0x3F)
	h := int(b[3] & 0x1F)
	day := int(b[4] & 0x1F)
	mon := time.Month(b[5] & 0x0F)
	year := 2000 + int(b[6])
	if h > 23 || min > 59 || day < 1 || day > 31 || mon < 1 || mon > 12 {
		return time.Time{}, fmt.Errorf("invalid cp56time2a: % x", b[:7])
	}
	return time.Date(year, mon, day, h, min, 0, ms*1e6, time.Local), nil
}

// flowNo 生成云快充交易流水号：
// 桩号(7字节BCD=14位)+枪号(1字节=2位)+年月日时分秒(12位)+自增序号(4位)。
func flowNo(deviceNo string, gunNo int, seq uint32) string {
	no := digitsOnly(deviceNo)
	if len(no) > 14 {
		no = no[len(no)-14:]
	}
	for len(no) < 14 {
		no = "0" + no
	}
	t := time.Now().Local()
	return fmt.Sprintf("%s%02d%s%04d", no, gunNo, t.Format("060102150405"), seq%10000)
}

func digitsOnly(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			sb.WriteByte(s[i])
		}
	}
	return sb.String()
}

// parseGunNo 从枪编号（如 320684000000000101）或枪序号解析 1~99 的枪号。
func parseGunNo(gunCode string) int {
	d := digitsOnly(gunCode)
	if len(d) >= 2 {
		v, _ := strconv.Atoi(d[len(d)-2:])
		return v
	}
	return 0
}
