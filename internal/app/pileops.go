package app

import (
	"strings"
)

// 桩的「运维状态」与「设备连通状态」严格分离。
//
// status（pending/online/offline）是**设备上报**的连通状态，
// 只有设备网关与离线巡检能写；
// maintenance_status（normal/fault/maintenance）是**人工标记**的运维状态，
// 由运营在后台标注「这台桩坏了」「这台桩在检修」。
//
// 两者为什么要分开：
//   - 设备在线 ≠ 桩能用。桩固件心跳正常，但枪线接、计费板故障，
//     设备侧完全看不出异常，只有现场知道 —— 这正是人工标记存在的意义；
//   - 反过来，桩被人拉去检修时它可能仍然连着网，
//     若把这个状态写进 status 就会污染「在线率」这类运营指标。
//
// 标记为故障/检修的桩：拒绝新的充电启动与新预约，
// 但不影响正在充电的订单，也不影响它继续上报心跳。

// pileMaintenanceStatuses 是 piles.maintenance_status 的合法取值。
var pileMaintenanceStatuses = map[string]bool{
	"normal":      true,
	"fault":       true,
	"maintenance": true,
}

// pileMaintenanceText 是给用户看的中文说明。
var pileMaintenanceText = map[string]string{
	"normal":      "正常",
	"fault":       "故障",
	"maintenance": "检修中",
}

// normalizeMaintenanceStatus 归一维护状态取值。
//
// 空串按 normal 处理（新建桩的默认状态）；
// 非法取值直接报错，不静默吞掉 —— 静默吞掉会让运营以为标记成功了。
func normalizeMaintenanceStatus(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "normal", nil
	}
	if !pileMaintenanceStatuses[s] {
		return "", fail(400, "非法的桩运维状态："+s)
	}
	return s, nil
}

// pileUnavailableReason 返回该桩因人工标记而不可用时的用户可见理由。
// 空串表示可用。
func pileUnavailableReason(maintenance string) string {
	switch maintenance {
	case "fault":
		return "该充电桩已标记为故障，暂停使用"
	case "maintenance":
		return "该充电桩正在检修，暂停使用"
	}
	return ""
}

// normalizeRatedPowerKw 归一额定功率。
//
// 上限 1000kW：市电充电桩最大也就几百 kW，超过这个数只会是录入手滑。
func normalizeRatedPowerKw(v float64) (float64, error) {
	if v < 0 {
		return 0, fail(400, "额定功率不能为负数")
	}
	if v > 1000 {
		return 0, fail(400, "额定功率超出合理范围（最大 1000kW）")
	}
	return v, nil
}
