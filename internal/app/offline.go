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
	// 离线桩上的枪不可能还在充电，一并回置为空闲，
	// 否则后台会看到「桩离线但枪在充电」的矛盾状态。
	_, _ = a.DB.Exec(`UPDATE guns SET status='idle' WHERE status='charging'
		AND pile_id IN (SELECT id FROM piles WHERE status='offline')`)
}
