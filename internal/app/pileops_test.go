package app

import (
	"testing"
)

// TestParsePileImportText 锁定批量导入文本的解析规则。
//
// 重点回归一个真实存在的坑：云快充桩编号是 14 位**纯数字**，
// 早期解析器把「第一个数字」当枪数，于是文档里写的示例
// "32068400000001,2" 会被解析成「枪数 32068400000001、桩编号为空」，
// 批量导入实际上一直不工作。
func TestParsePileImportText(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		wantDevice string
		wantGuns   int
		wantPower  float64
	}{
		{"纯桩编号", "32068400000001", "32068400000001", 0, 0},
		{"桩编号加枪数", "32068400000001,2", "32068400000001", 2, 0},
		{"桩编号加枪数加功率", "32068400000001,2,120", "32068400000001", 2, 120},
		{"只有枪数", "3", "", 3, 0},
		{"枪数加功率", "2,120", "", 2, 120},
		{"小数功率", "32068400000002,1,7.5", "32068400000002", 1, 7.5},
		{"非数字桩号", "ABC-001,2", "ABC-001", 2, 0},
		{"中文逗号与空格", "32068400000003，2 120", "32068400000003", 2, 120},
	}
	for _, c := range cases {
		items := parsePileImportText(c.text)
		if len(items) != 1 {
			t.Fatalf("%s: 期望解析出 1 行，实际 %d 行", c.name, len(items))
		}
		got := items[0]
		if got.DeviceNo != c.wantDevice {
			t.Errorf("%s: 桩编号 = %q，期望 %q", c.name, got.DeviceNo, c.wantDevice)
		}
		if got.GunCount != c.wantGuns {
			t.Errorf("%s: 枪数 = %d，期望 %d", c.name, got.GunCount, c.wantGuns)
		}
		if got.RatedPowerKw != c.wantPower {
			t.Errorf("%s: 额定功率 = %v，期望 %v", c.name, got.RatedPowerKw, c.wantPower)
		}
	}
}

// TestParsePileImportTextSkipsComments 注释行与空行必须被跳过。
func TestParsePileImportTextSkipsComments(t *testing.T) {
	text := "# 这是注释\n\n32068400000001,2\n   \n# another\n32068400000002,1\n"
	items := parsePileImportText(text)
	if len(items) != 2 {
		t.Fatalf("期望 2 行，实际 %d 行: %+v", len(items), items)
	}
	if items[0].DeviceNo != "32068400000001" || items[1].DeviceNo != "32068400000002" {
		t.Fatalf("桩编号解析错误: %+v", items)
	}
}

// TestNormalizeMaintenanceStatus 运维状态归一与校验。
func TestNormalizeMaintenanceStatus(t *testing.T) {
	if got, err := normalizeMaintenanceStatus(""); err != nil || got != "normal" {
		t.Fatalf("空值应归一为 normal，实际 %q err=%v", got, err)
	}
	for _, ok := range []string{"normal", "fault", "maintenance"} {
		if got, err := normalizeMaintenanceStatus(ok); err != nil || got != ok {
			t.Fatalf("%s 应被接受，实际 %q err=%v", ok, got, err)
		}
	}
	if _, err := normalizeMaintenanceStatus("broken"); err == nil {
		t.Fatal("非法取值必须被拒绝（静默吞掉会让运营以为标记成功了）")
	}
}

// TestPileUnavailableReason 故障/检修的桩必须给出可读理由。
func TestPileUnavailableReason(t *testing.T) {
	if r := pileUnavailableReason("normal"); r != "" {
		t.Fatalf("正常桩不应被拦截，实际 %q", r)
	}
	if r := pileUnavailableReason("fault"); r == "" {
		t.Fatal("故障桩必须被拦截")
	}
	if r := pileUnavailableReason("maintenance"); r == "" {
		t.Fatal("检修中的桩必须被拦截")
	}
}

// TestNormalizeRatedPowerKw 额定功率边界。
func TestNormalizeRatedPowerKw(t *testing.T) {
	if v, err := normalizeRatedPowerKw(0); err != nil || v != 0 {
		t.Fatalf("0 应被接受，实际 %v err=%v", v, err)
	}
	if v, err := normalizeRatedPowerKw(120.5); err != nil || v != 120.5 {
		t.Fatalf("120.5 应被接受，实际 %v err=%v", v, err)
	}
	if _, err := normalizeRatedPowerKw(-1); err == nil {
		t.Fatal("负数额定功率必须被拒绝")
	}
	if _, err := normalizeRatedPowerKw(5000); err == nil {
		t.Fatal("超出合理范围的额定功率必须被拒绝")
	}
}
