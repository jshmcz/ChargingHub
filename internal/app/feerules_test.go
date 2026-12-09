package app

import (
	"testing"
)

// 场站级计费规则（免单时长 / 起步价 / 封顶价）的回归测试。
//
// 这三条规则直接决定「用户被扣多少钱」，算错就是资损，
// 因此每条规则都要有独立用例，并覆盖边界（刚好等于、超过、时长未知）。

func TestApplyFeeRulesNoop(t *testing.T) {
	// 未配置任何规则 → 明细原样不动。
	bd := ChargeBreakdown{EnergyFeeCents: 1000, ServiceFeeCents: 200}
	adj := applyFeeRules(&bd, FeeRules{}, 60)
	if bd.EnergyFeeCents != 1000 || bd.ServiceFeeCents != 200 {
		t.Fatalf("no rules must not change breakdown: %+v", bd)
	}
	if adj.FreeWaivedCents != 0 || adj.MinFeeRaisedCents != 0 || adj.MaxFeeCappedCents != 0 {
		t.Fatalf("adjust must be zero: %+v", adj)
	}
}

func TestApplyFeeRulesFreeMinutesFullyFree(t *testing.T) {
	// 订单时长 20 分钟 < 免单时长 30 分钟 → 电费全免。
	bd := ChargeBreakdown{EnergyFeeCents: 500, ServiceFeeCents: 100}
	adj := applyFeeRules(&bd, FeeRules{FreeMinutes: 30}, 20)
	if bd.EnergyFeeCents != 0 {
		t.Fatalf("energy fee should be fully waived, got %d", bd.EnergyFeeCents)
	}
	if !adj.FullyFree {
		t.Fatalf("FullyFree should be true: %+v", adj)
	}
	if adj.FreeWaivedCents != 500 {
		t.Fatalf("waived should be 500, got %d", adj.FreeWaivedCents)
	}
	// 服务费按度计，不参与免单。
	if bd.ServiceFeeCents != 100 {
		t.Fatalf("service fee must not be discounted, got %d", bd.ServiceFeeCents)
	}
}

func TestApplyFeeRulesFreeMinutesExactlyEqual(t *testing.T) {
	// 时长刚好等于免单时长 → 仍然全免（边界）。
	bd := ChargeBreakdown{EnergyFeeCents: 500}
	adj := applyFeeRules(&bd, FeeRules{FreeMinutes: 30}, 30)
	if bd.EnergyFeeCents != 0 || !adj.FullyFree {
		t.Fatalf("duration == free minutes should be fully free: %+v", bd)
	}
}

func TestApplyFeeRulesFreeMinutesProportional(t *testing.T) {
	// 时长 60 分钟、免单 30 分钟 → 电费折半（向下取整）。
	bd := ChargeBreakdown{EnergyFeeCents: 1001, ServiceFeeCents: 333}
	adj := applyFeeRules(&bd, FeeRules{FreeMinutes: 30}, 60)
	// 1001 * 30 / 60 = 500.5 → 500
	if bd.EnergyFeeCents != 500 {
		t.Fatalf("energy fee should be 500, got %d", bd.EnergyFeeCents)
	}
	if adj.FreeWaivedCents != 501 {
		t.Fatalf("waived should be 501, got %d", adj.FreeWaivedCents)
	}
	if adj.FullyFree {
		t.Fatalf("FullyFree must be false")
	}
	// 服务费不参与折减。
	if bd.ServiceFeeCents != 333 {
		t.Fatalf("service fee must not change, got %d", bd.ServiceFeeCents)
	}
}

func TestApplyFeeRulesFreeMinutesUnknownDuration(t *testing.T) {
	// 时长未知（异常路径 end_at 为空）→ 免单不生效，但起步价/封顶仍生效。
	bd := ChargeBreakdown{EnergyFeeCents: 1000}
	applyFeeRules(&bd, FeeRules{FreeMinutes: 30, MinFeeCents: 5000}, 0)
	if bd.EnergyFeeCents != 5000 {
		t.Fatalf("min fee should still apply, got %d", bd.EnergyFeeCents)
	}
}

func TestApplyFeeRulesMinFee(t *testing.T) {
	// 电费 300 < 起步价 1000 → 抬底到 1000。
	bd := ChargeBreakdown{EnergyFeeCents: 300, ServiceFeeCents: 50}
	adj := applyFeeRules(&bd, FeeRules{MinFeeCents: 1000}, 60)
	if bd.EnergyFeeCents != 1000 {
		t.Fatalf("energy fee should be raised to 1000, got %d", bd.EnergyFeeCents)
	}
	if adj.MinFeeRaisedCents != 700 {
		t.Fatalf("raised should be 700, got %d", adj.MinFeeRaisedCents)
	}
	// 服务费不受影响，金额 = 电费 + 服务费。
	if bd.ServiceFeeCents != 50 {
		t.Fatalf("service fee must not change, got %d", bd.ServiceFeeCents)
	}
}

func TestApplyFeeRulesMinFeeNotTriggered(t *testing.T) {
	// 电费高于起步价 → 不动。
	bd := ChargeBreakdown{EnergyFeeCents: 5000}
	adj := applyFeeRules(&bd, FeeRules{MinFeeCents: 1000}, 60)
	if bd.EnergyFeeCents != 5000 || adj.MinFeeRaisedCents != 0 {
		t.Fatalf("min fee must not trigger: %+v", bd)
	}
}

func TestApplyFeeRulesMaxFee(t *testing.T) {
	// 电费 5000 > 封顶 2000 → 压到 2000。
	bd := ChargeBreakdown{EnergyFeeCents: 5000, ServiceFeeCents: 100}
	adj := applyFeeRules(&bd, FeeRules{MaxFeeCents: 2000}, 60)
	if bd.EnergyFeeCents != 2000 {
		t.Fatalf("energy fee should be capped to 2000, got %d", bd.EnergyFeeCents)
	}
	if adj.MaxFeeCappedCents != 3000 {
		t.Fatalf("capped should be 3000, got %d", adj.MaxFeeCappedCents)
	}
	if bd.ServiceFeeCents != 100 {
		t.Fatalf("service fee must not change, got %d", bd.ServiceFeeCents)
	}
}

func TestApplyFeeRulesMaxFeeZeroMeansUnlimited(t *testing.T) {
	// 封顶价 0 = 不封顶。
	bd := ChargeBreakdown{EnergyFeeCents: 999999}
	applyFeeRules(&bd, FeeRules{MaxFeeCents: 0}, 60)
	if bd.EnergyFeeCents != 999999 {
		t.Fatalf("max fee 0 must mean unlimited, got %d", bd.EnergyFeeCents)
	}
}

func TestApplyFeeRulesOrderFreeThenMinThenMax(t *testing.T) {
	// 完整链路：免单折减 → 起步价抬底 → 封顶封顶。
	// 电费 1000、时长 60、免单 30 → 折半 500；
	// 起步价 800 → 抬到 800；封顶 600 → 压到 600。
	bd := ChargeBreakdown{EnergyFeeCents: 1000}
	adj := applyFeeRules(&bd, FeeRules{FreeMinutes: 30, MinFeeCents: 800, MaxFeeCents: 600}, 60)
	if bd.EnergyFeeCents != 600 {
		t.Fatalf("final energy fee should be 600, got %d", bd.EnergyFeeCents)
	}
	if adj.FreeWaivedCents != 500 || adj.MinFeeRaisedCents != 300 || adj.MaxFeeCappedCents != 200 {
		t.Fatalf("adjust chain wrong: %+v", adj)
	}
}

func TestApplyFeeRulesFullyFreeSkipsMinFee(t *testing.T) {
	// 整单免单时起步价不再把电费抬回来 —— 免单时长形同虚设。
	bd := ChargeBreakdown{EnergyFeeCents: 0, ServiceFeeCents: 0}
	adj := applyFeeRules(&bd, FeeRules{FreeMinutes: 30, MinFeeCents: 1000}, 10)
	if bd.EnergyFeeCents != 0 {
		t.Fatalf("fully free order must stay 0, got %d", bd.EnergyFeeCents)
	}
	if adj.MinFeeRaisedCents != 0 {
		t.Fatalf("min fee must be skipped on fully free: %+v", adj)
	}
}

func TestScaleBreakdownKeepsSegmentSum(t *testing.T) {
	// 分时模式打折后，各段电费之和必须仍等于总额（对账口径）。
	bd := ChargeBreakdown{
		EnergyFeeCents: 1000,
		BilledEnergyWh: 9000,
		Segments: []ChargeSegment{
			{BilledEnergyWh: 3000, EnergyFee: 600},
			{BilledEnergyWh: 2000, EnergyFee: 400},
			{BilledEnergyWh: 4000, EnergyFee: 400},
		},
	}
	scaleBreakdown(&bd, 30, 60) // 折半
	if bd.EnergyFeeCents != 500 {
		t.Fatalf("energy fee should be 500, got %d", bd.EnergyFeeCents)
	}
	var sum int64
	for _, s := range bd.Segments {
		sum += s.EnergyFee
	}
	if sum != bd.EnergyFeeCents {
		t.Fatalf("segment sum %d != total %d", sum, bd.EnergyFeeCents)
	}
}

func TestOrderDurationMinutes(t *testing.T) {
	cases := []struct {
		start, end string
		want       int64
	}{
		{"2026-01-01T10:00:00Z", "2026-01-01T10:30:00Z", 30},
		{"2026-01-01T10:00:00Z", "2026-01-01T11:00:00Z", 60},
		{"2026-01-01T10:00:00Z", "2026-01-01T10:00:00Z", 0}, // 零时长
		{"2026-01-01T10:00:00Z", "2026-01-01T09:00:00Z", 0}, // 结束早于开始
		{"", "2026-01-01T10:00:00Z", 0},                      // 缺开始
		{"2026-01-01T10:00:00Z", "", 0},                      // 缺结束
		{"bad", "bad", 0},
	}
	for _, c := range cases {
		if got := orderDurationMinutes(c.start, c.end); got != c.want {
			t.Errorf("orderDurationMinutes(%q,%q)=%d want %d", c.start, c.end, got, c.want)
		}
	}
}

func TestFeeRulesFromSnapshot(t *testing.T) {
	// 老订单快照没有这三个字段 → 全部为 0 → 不生效。
	rules := feeRulesFromSnapshot(TariffSnapshot{Mode: "flat", PriceCentsPerKWh: 100})
	if rules.FreeMinutes != 0 || rules.MinFeeCents != 0 || rules.MaxFeeCents != 0 {
		t.Fatalf("legacy snapshot must yield zero rules: %+v", rules)
	}
	// 新快照带规则。
	rules = feeRulesFromSnapshot(TariffSnapshot{Mode: "flat", FreeMinutes: 15, MinFeeCents: 500, MaxFeeCents: 3000})
	if rules.FreeMinutes != 15 || rules.MinFeeCents != 500 || rules.MaxFeeCents != 3000 {
		t.Fatalf("rules not read from snapshot: %+v", rules)
	}
}
