package app

import (
	"time"
)

// 场站级计费规则（免单时长 / 起步价 / 封顶价）。
//
// 这三项与「电价 / 服务费 / 损耗率」同属计费口径，因此遵循同一条铁律：
// **按下单时的约定计费** —— 规则在建单瞬间随费率快照一起冻结，
// 充电期间运营改规则不影响已经开始的订单。
//
// ── 口径定义 ────────────────────────────────────────────────
//
// 免单时长 free_minutes：
//
//	订单前 N 分钟免单。两种情形：
//	  (a) 订单计费时长 ≤ N 分钟 → 电费全免（该单不收电费）。
//	      「拔枪即走」的真实场景里电量≈0，服务费按度计自然也是 0，
//	      整单账单为 0，与「用户在免单时长内拔枪结束不扣费」的运营承诺一致。
//	  (b) 订单计费时长 > N 分钟 → 按**可计费时长占比**折减电费：
//	      电费 × (总时长 - N) / 总时长，向下取整到分（少收可以，多收不行）。
//	      这里按时间占比折减而非「精确扣掉前 N 分钟的电量」，
//	      原因是分时模式下各段电价不同，精确扣减需要按分钟重切分时区间，
//	      复杂度与出错风险都高得多；时间占比折减口径简单、运营可预期。
//
// 起步价 min_fee_cents：
//
//	折减后的电费低于此值时按此值收取（保底）。
//	0 电量会话（拔枪即走、启动失败）同样适用 —— 起步价正是为这种场景存在的。
//
// 封顶价 max_fee_cents：
//
//	抬底后的电费高于此值时按此值收取（封顶）。0 表示不封顶。
//
// 生效顺序固定为：免单 → 起步价 → 封顶。
//
// ── 为什么这三条只作用于电费 ────────────────────────────────
//
// 订单总额 = 电费 + 服务费。服务费是场站按度收取的固定项，
// 压低它等于让场站白干，抬高它会凭空制造收入；真正随规则浮动的只有电费。
// 落库后 energy_fee_cents + service_fee_cents 恒等于 amount_cents，报表口径不变。
// 前端表单里这三项的标签统一带「电费」二字，避免运营误以为是订单总额封顶。

// FeeRules 场站级计费规则。
type FeeRules struct {
	// FreeMinutes 免单时长（分钟）。订单前 N 分钟免单。
	FreeMinutes int
	// MinFeeCents 起步价（分）。电费保底。
	MinFeeCents int64
	// MaxFeeCents 封顶价（分）。电费上限，0 = 不封顶。
	MaxFeeCents int64
}

// feeRulesFromSnapshot 从费率快照取出场站级计费规则。
//
// 老订单的快照 JSON 里没有这三个字段，反序列化为 0 → 全部不生效，
// 与「老订单回退读当前费率」的既有兼容策略保持一致。
func feeRulesFromSnapshot(snap TariffSnapshot) FeeRules {
	return FeeRules{
		FreeMinutes: snap.FreeMinutes,
		MinFeeCents: snap.MinFeeCents,
		MaxFeeCents: snap.MaxFeeCents,
	}
}

// FeeAdjust 记录本次计费规则的实际调整结果，写入 tariff_detail 便于对账。
type FeeAdjust struct {
	// DurationMinutes 订单计费时长（分钟）。0 = 时长未知。
	DurationMinutes int64
	// FreeMinutes 生效的免单时长（分钟）。
	FreeMinutes int
	// FreeWaivedCents 免单折减掉的电费（分）。
	FreeWaivedCents int64
	// FullyFree 电费是否全免（时长完全落在免单窗口内）。
	FullyFree bool
	// MinFeeCents 生效的起步价（分）。
	MinFeeCents int64
	// MinFeeRaisedCents 起步价抬底补上的电费（分）。
	MinFeeRaisedCents int64
	// MaxFeeCents 生效的封顶价（分）。
	MaxFeeCents int64
	// MaxFeeCappedCents 封顶削掉的电费（分）。
	MaxFeeCappedCents int64
}

// applyFeeRules 把场站级计费规则应用到计费明细上（原地修改 bd）。
//
// durationMin 为订单计费时长（分钟）；<= 0 表示时长未知
// （异常路径下订单没有 end_at），此时免单时长无法生效，其余规则照常。
func applyFeeRules(bd *ChargeBreakdown, rules FeeRules, durationMin int64) FeeAdjust {
	adj := FeeAdjust{
		DurationMinutes: durationMin,
		FreeMinutes:     rules.FreeMinutes,
		MinFeeCents:     rules.MinFeeCents,
		MaxFeeCents:     rules.MaxFeeCents,
	}
	if bd == nil {
		return adj
	}

	// 1) 免单时长。
	if rules.FreeMinutes > 0 && durationMin > 0 {
		free := int64(rules.FreeMinutes)
		if free > durationMin {
			free = durationMin
		}
		payable := durationMin - free
		if payable < 0 {
			payable = 0
		}
		if payable == 0 {
			// 电费全免。服务费按实际计费电量计（此时电量≈0，服务费本就≈0）。
			adj.FullyFree = true
			adj.FreeWaivedCents = bd.EnergyFeeCents
			bd.EnergyFeeCents = 0
			for i := range bd.Segments {
				bd.Segments[i].EnergyFee = 0
			}
		} else {
			// 部分免单：按可计费时长占比折减电费（服务费不参与）。
			adj.FreeWaivedCents = bd.EnergyFeeCents - scaleByRatio(bd.EnergyFeeCents, payable, durationMin)
			scaleBreakdown(bd, payable, durationMin)
		}
	}

	// 2) 起步价抬底。
	//
	// 电费全免时跳过：运营配了免单时长就是想免掉这笔钱，
	// 再用起步价把它抬回来等于免单时长形同虚设。
	if !adj.FullyFree && rules.MinFeeCents > 0 && bd.EnergyFeeCents < rules.MinFeeCents {
		adj.MinFeeRaisedCents = rules.MinFeeCents - bd.EnergyFeeCents
		bd.EnergyFeeCents = rules.MinFeeCents
	}

	// 3) 封顶价封顶。
	if rules.MaxFeeCents > 0 && bd.EnergyFeeCents > rules.MaxFeeCents {
		adj.MaxFeeCappedCents = bd.EnergyFeeCents - rules.MaxFeeCents
		bd.EnergyFeeCents = rules.MaxFeeCents
	}

	bd.FeeAdjust = adj
	return adj
}

// scaleByRatio 按比例缩放金额，向下取整到分（少收可以，多收不行）。
func scaleByRatio(v, num, den int64) int64 {
	if den <= 0 || num <= 0 {
		return 0
	}
	if num > den {
		num = den
	}
	return v * num / den
}

// scaleBreakdown 按比例缩放明细里的电费，并**保持「各段之和 == 总额」**。
//
// 为什么需要单独处理各段：
//
//	TOU 模式的明细里每段都带了自己的电费，对账时运营会核对
//	「各段加起来是不是等于总额」。如果只在总额层面打折，
//	各段之和就会大于总额，对账立刻对不上。
//	这里用累计分子做差的方式重新分配，保证：
//	  Σ seg.EnergyFee == bd.EnergyFeeCents
//
// 分配依据是各段的计费电量占比。
// 服务费不参与折减（按度收取的固定项），因此各段的服务费保持原值。
func scaleBreakdown(bd *ChargeBreakdown, num, den int64) {
	if bd == nil || den <= 0 || num <= 0 {
		return
	}
	if num > den {
		num = den
	}
	if len(bd.Segments) == 0 {
		bd.EnergyFeeCents = scaleByRatio(bd.EnergyFeeCents, num, den)
		return
	}
	newEnergy := scaleByRatio(bd.EnergyFeeCents, num, den)

	// 分母用各段自身的电量之和，保证「累计分子做差」后严格等于 newEnergy。
	var totalWh int64
	for i := range bd.Segments {
		totalWh += bd.Segments[i].BilledEnergyWh
	}
	if totalWh <= 0 {
		// 没有电量可按比例分配（异常明细），退化为整体缩放。
		for i := range bd.Segments {
			bd.Segments[i].EnergyFee = 0
		}
		bd.EnergyFeeCents = newEnergy
		return
	}
	var cumWh int64
	var cumEnergy int64
	for i := range bd.Segments {
		cumWh += bd.Segments[i].BilledEnergyWh
		segEnergy := newEnergy * cumWh / totalWh - cumEnergy
		cumEnergy = newEnergy * cumWh / totalWh
		bd.Segments[i].EnergyFee = segEnergy
	}
	bd.EnergyFeeCents = newEnergy
}

// orderDurationMinutes 计算订单的计费时长（分钟）。
//
// 口径：end_at - start_at。任一为空或解析失败返回 0（时长未知）。
//
// 时间戳统一为 UTC（见 internal/clock），这里用 RFC3339 解析；
// 兼容历史上写入的带偏移格式（RFC3339 同样能解析）。
func orderDurationMinutes(startAt, endAt string) int64 {
	if startAt == "" || endAt == "" {
		return 0
	}
	start, err := time.Parse(time.RFC3339, startAt)
	if err != nil {
		return 0
	}
	end, err := time.Parse(time.RFC3339, endAt)
	if err != nil {
		return 0
	}
	d := end.Sub(start)
	if d <= 0 {
		return 0
	}
	return int64(d / time.Minute)
}
