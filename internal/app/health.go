package app

import (
	"context"
	"net/http"
	"time"

	"github.com/jshmcz/ChargingHub/internal/clock"
)

// contextWithTimeout 给请求派生一个带超时的 context。
func contextWithTimeout(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), d)
}

// healthz 健康检查。
//
// 此前系统没有任何健康检查端点，Docker 的 restart: unless-stopped 只能看进程是否存活，
// 数据库损坏 / 连接失败 / SQLite 锁死时进程依然「健康」，编排器无法发现和摘流。
// 这里返回数据库连通性，让探针能真正判断服务可用性。
//
// 注意：DB 是单连接池（SetMaxOpenConns(1)），探针本身会占用那唯一一条连接，
// 因此这里用一个很短的 Ping 超时，避免高频探针把业务请求饿死。
//
// 脱敏（P2「healthz 脱敏」）：早期把 err.Error() 直接写进响应体，
// 而 SQLite 的错误文本里带磁盘路径（"unable to open database file: /vol1/.../charginghub.db"），
// 等于对外公开了部署目录结构。这里只回「ok / error」，
// 详细原因写进日志。
func (a *App) healthz(w http.ResponseWriter, r *http.Request) {
	type result struct {
		Status string `json:"status"`
		DB     string `json:"db"`
		Time   string `json:"time"`
	}
	// version 不再对外回显：未鉴权的 /healthz 暴露构建版本，
	// 便于攻击者按版本号匹配已知 CVE。版本仍由构建注入、在启动日志里可见。
	out := result{Status: "ok", DB: "ok", Time: clock.NowString()}

	ctx, cancel := contextWithTimeout(r, 2*time.Second)
	defer cancel()
	if err := a.DB.PingContext(ctx); err != nil {
		out.Status = "degraded"
		out.DB = "error"
		// 详细原因只进日志，不进响应体。
		appLog.Printf("healthz: database ping failed: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, out)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
