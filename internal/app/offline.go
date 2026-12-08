package app

import (
	"time"
)

// pileOfflineTimeout 桩的离线判定阈值。
//
// 网关在收到 0x01 登录 / 0x03 心跳时更新 piles.last_seen_at，
// 但此前系统里没有任何一处把 status 写成 'offline' ——
// 后台桩列表因此永远显示「在线」，运维无法据此判断桩是否掉线。
const pileOfflineTimeout = 3 * time.Minute

// markOfflinePiles 把超过心跳超时未上报的桩标记为离线。
// 只处理当前仍是 online 状态的桩，避免每 10 秒重复写库。
//
// 注意：这里只改设备连通状态（status），绝不碰运营启用状态（enabled）——
// 一台掉线的桩依然可能是「启用」的，运营要能区分「设备离线」和「桩已停用」。
func (a *App) markOfflinePiles() {
	cutoff := time.Now().Add(-pileOfflineTimeout).Format(time.RFC3339)
	res, err := a.DB.Exec(`UPDATE piles SET status='offline' WHERE status='online' AND last_seen_at<>'' AND last_seen_at<?`, cutoff)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		a.logf("piles marked offline: %d (no heartbeat for over %s)", n, pileOfflineTimeout)
	}
	// 注意：这里**不**直接把枪置为空闲。
	//
	// 桩掉线不代表充电已经结束 —— 桩可能只是断了网，物理上还在给车充电。
	// 提前把枪置空会与「该枪仍有 charging 订单」的事实矛盾：
	// 业务侧的 gunBusy 是按订单判忙的，结果是界面显示空闲、接口判定占用。
	//
	// 枪的释放统一由三个入口负责（互不重叠）：
	//   - 桩端上报结束（0x3B，设备网关）
	//   - 用户/运营手动停止、余额断电（releaseGun）
	//   - 掉线看门狗超时收口（reapStaleChargingOrders）
}
