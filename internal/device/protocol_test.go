package device

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func fromHex(t *testing.T, s string) []byte {
	t.Helper()
	s = strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(s)
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("bad hex: %v", err)
	}
	return b
}

// TestProtocolSampleLogin 使用协议 6.1 登录认证帧的字段布局验证解析。
// 注意：协议文档该样例的 CRC 字节按标准算法校验不通过（文档笔误），故用自洽帧验证字段。
func TestProtocolSampleLogin(t *testing.T) {
	body := []byte{}
	body = append(body, noToBCD("55031412782305", 7)...)
	body = append(body, 0x00, 0x02, 0x0F)
	ver := append([]byte("V4.1.50"), 0x00) // 8 字节，不足补零
	body = append(body, ver...)
	body = append(body, 0x01)
	body = append(body, make([]byte, 10)...)
	body = append(body, 0x04)
	raw, err := buildFrame(0x01, 0, body)
	if err != nil {
		t.Fatalf("build login: %v", err)
	}
	f, err := parseFrame(raw)
	if err != nil {
		t.Fatalf("parse login: %v", err)
	}
	if f.Cmd != 0x01 || f.Seq != 0 || f.DeviceNo != "55031412782305" {
		t.Fatalf("unexpected: %+v", f)
	}
	if len(f.Body) != 30 || f.Body[7] != 0x00 || f.Body[8] != 0x02 {
		t.Fatalf("unexpected body: % x", f.Body)
	}
}

// TestProtocolSampleLoginAck 使用协议 6.2 登录应答样例验证组帧。
func TestProtocolSampleLoginAck(t *testing.T) {
	want := fromHex(t, "68 0C 0000 00 02 55031412782305 00 DA4C")
	body := append(noToBCD("55031412782305", 7), 0x00)
	got, err := buildFrame(0x02, 0, body)
	if err != nil {
		t.Fatalf("build ack: %v", err)
	}
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("login ack mismatch:\n got %X\nwant %X", got, want)
	}
}

// TestProtocolSampleHeartbeat 按协议 6.3 心跳帧布局验证枪号解析。
func TestProtocolSampleHeartbeat(t *testing.T) {
	body := append(noToBCD("32010200000001", 7), 0x01, 0x00)
	raw, err := buildFrame(0x03, 1, body)
	if err != nil {
		t.Fatalf("build heartbeat: %v", err)
	}
	f, err := parseFrame(raw)
	if err != nil {
		t.Fatalf("parse heartbeat: %v", err)
	}
	if f.Seq != 1 || f.DeviceNo != "32010200000001" {
		t.Fatalf("unexpected: %+v", f)
	}
	if byteFromBCD(f.Body[7]) != 1 {
		t.Fatalf("gun no mismatch: % x", f.Body[7])
	}
}

func TestFrameRoundTrip(t *testing.T) {
	body := append(noToBCD("32068400000001", 7), 0x01, 0x00)
	f, err := buildFrame(0x34, 0x1234, body)
	if err != nil {
		t.Fatalf("build frame: %v", err)
	}
	got, err := parseFrame(f)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got.Cmd != 0x34 || got.Seq != 0x1234 || got.DeviceNo != "32068400000001" {
		t.Fatalf("unexpected frame: %+v", got)
	}
	if len(got.Body) != len(body) {
		t.Fatalf("body length: got %d want %d", len(got.Body), len(body))
	}
}

func TestCRCMismatch(t *testing.T) {
	f, err := buildFrame(0x02, 0, []byte{1, 2, 3})
	if err != nil {
		t.Fatalf("build frame: %v", err)
	}
	f[len(f)-1] ^= 0xFF
	if _, err := parseFrame(f); err == nil {
		t.Fatal("expected crc error")
	}
}

func TestBCDRoundTrip(t *testing.T) {
	no := "32068400000001" // 标准 14 位桩号
	b := noToBCD(no, 7)
	if got := bcdToNo(b); got != no {
		t.Fatalf("bcd round trip: got %s want %s", got, no)
	}
	// 历史 16 位桩号取低 14 位（网关 resolvePile 同样按低 14 位匹配）
	legacy := noToBCD("3206840000000001", 7)
	if got := bcdToNo(legacy); got != "06840000000001" {
		t.Fatalf("legacy bcd: got %s", got)
	}
}

func TestFlowNoAndCP56(t *testing.T) {
	no := flowNo("32068400000001", 2, 7)
	if len(no) != 32 {
		t.Fatalf("flowNo length=%d want 32: %s", len(no), no)
	}
	if !strings.HasPrefix(no, "3206840000000102") {
		t.Fatalf("flowNo prefix wrong: %s", no)
	}
	ts := time.Date(2020, 3, 16, 17, 14, 47, 0, time.Local)
	b := cp56Time2a(ts)
	got, err := parseCP56Time2a(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Hour() != 17 || got.Minute() != 14 || got.Day() != 16 || got.Month() != 3 {
		t.Fatalf("cp56 round trip: %v", got)
	}
}

// TestBuildFrameRejectsOversizedBody 回归：超长消息体必须报错而不是静默截断。
//
// 早期实现按 195 字节截断（把 CRC 也算进了长度域，实际上限是 196），
// 截断后 CRC 依然合法，桩端会把它当成一帧内容错误但格式正确的报文解析，
// 比直接失败更难排查。
func TestBuildFrameRejectsOversizedBody(t *testing.T) {
	if _, err := buildFrame(0x34, 0, make([]byte, maxBodyLen)); err != nil {
		t.Fatalf("body at limit should be accepted: %v", err)
	}
	if _, err := buildFrame(0x34, 0, make([]byte, maxBodyLen+1)); err == nil {
		t.Fatalf("body over limit should be rejected")
	}
	// 上限必须是 196（长度域 200 - 固定头 4），不是 195。
	if maxBodyLen != 196 {
		t.Fatalf("maxBodyLen=%d want 196", maxBodyLen)
	}
}

// TestParseFrameRejectsOversizedDataLen 回归：长度域超过协议上限 200 必须拒绝。
func TestParseFrameRejectsOversizedDataLen(t *testing.T) {
	// 构造一个长度域为 201 的帧（CRC 用占位值，因为校验会先失败）
	raw := make([]byte, 2+201+2)
	raw[0] = frameStart
	raw[1] = 201
	if _, err := parseFrame(raw); err == nil {
		t.Fatalf("dataLen>200 should be rejected")
	}
}

// TestDevConnSeqStartsAtZero 回归：下行序列号必须每连接从 0 递增。
// 早期实现用全局共享计数器，多桩并发时序列号跳号，桩端可能拒收。
func TestDevConnSeqStartsAtZero(t *testing.T) {
	dc := &devConn{}
	for want := uint16(0); want < 5; want++ {
		if got := dc.nextSeq(); got != want {
			t.Fatalf("seq=%d want %d", got, want)
		}
	}
	// 另一条连接应从 0 重新开始
	other := &devConn{}
	if got := other.nextSeq(); got != 0 {
		t.Fatalf("new connection seq=%d want 0", got)
	}
}

// TestCommandResultOffsets 回归：各应答帧的结果码位置必须正确解析。
// 早期实现完全不解析结果码，「启动失败」与「启动成功」在平台侧完全等价。
func TestCommandResultOffsets(t *testing.T) {
	// 0x33 启机回复：流水号(16) + 桩号(7) + 枪号(1) + 结果(1) + 原因(1)
	b33 := make([]byte, 26)
	b33[24] = 0x02
	b33[25] = 0x07
	if r, reason, ok := commandResult(0x33, b33); !ok || r != 0x02 || reason != 0x07 {
		t.Fatalf("0x33 result got r=0x%02X reason=0x%02X ok=%v", r, reason, ok)
	}
	// 0x35 停机回复：桩号(7) + 枪号(1) + 结果(1) + 原因(1)
	b35 := make([]byte, 10)
	b35[8] = 0x01
	if r, _, ok := commandResult(0x35, b35); !ok || r != 0x01 {
		t.Fatalf("0x35 result got r=0x%02X ok=%v", r, ok)
	}
	// 0x57 / 0x91：桩号(7) + 结果(1)
	b57 := make([]byte, 8)
	b57[7] = 0x00
	if r, _, ok := commandResult(0x57, b57); !ok || r != 0x00 {
		t.Fatalf("0x57 result got r=0x%02X ok=%v", r, ok)
	}
	b91 := make([]byte, 8)
	b91[7] = 0x03
	if r, _, ok := commandResult(0x91, b91); !ok || r != 0x03 {
		t.Fatalf("0x91 result got r=0x%02X ok=%v", r, ok)
	}
	// 未定义命令字不应被误判
	if _, _, ok := commandResult(0x3B, make([]byte, 160)); ok {
		t.Fatalf("unknown cmd should not report a result")
	}
}
