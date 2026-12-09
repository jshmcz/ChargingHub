package app

import (
	"github.com/jshmcz/ChargingHub/internal/clock"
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
	cutoff := clock.Format2(clock.Now().Add(-pileOfflineTimeout))
	// 先取出本轮要转离线的桩（含租户与桩号），用于产生告警。
	//
	// 为什么要单独查一遍：UPDATE 只返回影响行数，拿不到「是哪几台桩」。
	// 而告警必须带上 device_no 与 tenant_id，运营才知道是哪台桩掉了。
	offline := make([]struct {
		tenantID int64
		deviceNo string
	}, 0)
	rows, err := a.DB.Query(`SELECT id,tenant_id,device_no FROM piles
		WHERE status='online' AND last_seen_at<>'' AND last_seen_at<?`, cutoff)
	if err == nil {
		for rows.Next() {
			var id, tenantID int64
			var deviceNo string
			if rows.Scan(&id, &tenantID, &deviceNo) == nil {
				offline = append(offline, struct {
					tenantID int64
					deviceNo string
				}{tenantID, deviceNo})
			}
		}
		rows.Close()
	}
	res, err := a.DB.Exec(`UPDATE piles SET status='offline' WHERE status='online' AND last_seen_at<>'' AND last_seen_at<?`, cutoff)
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		a.logf("piles marked offline: %d (no heartbeat for over %s)", n, pileOfflineTimeout)
		// 每台掉线的桩产生一条告警（raiseAlert 内部有 30 分钟去重窗口，
		// 不会因为每 10 秒一轮的调度而刷屏）。
		for _, p := range offline {
			a.raiseAlert(p.tenantID, alertLevelWarn, "pile_offline", "充电桩离线",
				"充电桩 "+p.deviceNo+" 已超过 "+pileOfflineTimeout.String()+" 未上报心跳，请检查网络与桩体供电。", p.deviceNo)
		}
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
