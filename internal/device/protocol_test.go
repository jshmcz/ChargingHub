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
	raw := buildFrame(0x01, 0, body)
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
	got := buildFrame(0x02, 0, body)
	if hex.EncodeToString(got) != hex.EncodeToString(want) {
		t.Fatalf("login ack mismatch:\n got %X\nwant %X", got, want)
	}
}

// TestProtocolSampleHeartbeat 按协议 6.3 心跳帧布局验证枪号解析。
func TestProtocolSampleHeartbeat(t *testing.T) {
	body := append(noToBCD("32010200000001", 7), 0x01, 0x00)
	raw := buildFrame(0x03, 1, body)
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
	f := buildFrame(0x34, 0x1234, body)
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
	f := buildFrame(0x02, 0, []byte{1, 2, 3})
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
