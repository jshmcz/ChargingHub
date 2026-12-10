package app

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"
)

// 中间件链：panic 恢复 → 请求 ID → 安全响应头 → CORS → 路由。
//
// 早期只有一层 cors()，没有任何 panic 恢复与请求 ID：
//   - 一个未捕获的 panic 会让 net/http 直接断开连接，客户端只看到
//     「Empty reply from server」，运维在日志里也找不到堆栈；
//   - 排查线上问题时无法把一条请求的日志串起来（一次充电要穿过
//     调度器、网关、通知三条链路，没有 request id 就无法关联）。
func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("GET /api/health", a.healthz)
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /api/me", a.requireAuth(a.me))
	mux.HandleFunc("POST /api/logout", a.requireAuth(a.logout))
	mux.HandleFunc("PUT /api/me/password", a.requireAuth(a.changePassword))

	tenantManage := requireRoles("tenant_admin", "operator")
	tenantAdmin := requireRoles("tenant_admin")

	mux.HandleFunc("GET /api/tenants", a.requireAuth(requireRoles("super")(a.listTenants)))
	mux.HandleFunc("POST /api/tenants", a.requireAuth(requireRoles("super")(a.createTenant)))
	mux.HandleFunc("PUT /api/tenants/{id}", a.requireAuth(requireRoles("super")(a.updateTenant)))

	userCreate := requireRoles("super", "tenant_admin", "operator")
	mux.HandleFunc("POST /api/users", a.requireAuth(userCreate(a.createUser)))
	mux.HandleFunc("GET /api/users", a.requireAuth(tenantManage(a.listUsers)))
	mux.HandleFunc("PUT /api/users/{id}", a.requireAuth(tenantManage(a.updateUser)))
	mux.HandleFunc("POST /api/users/{id}/password", a.requireAuth(tenantManage(a.resetPassword)))

	mux.HandleFunc("GET /api/stations", a.requireAuth(a.listStations))
	mux.HandleFunc("POST /api/stations", a.requireAuth(tenantManage(a.createStation)))
	mux.HandleFunc("PUT /api/stations/{id}", a.requireAuth(tenantManage(a.updateStation)))
	mux.HandleFunc("DELETE /api/stations/{id}", a.requireAuth(tenantManage(a.deleteStation)))
	mux.HandleFunc("GET /api/stations/{id}/tariffs", a.requireAuth(a.getStationTariffs))
	mux.HandleFunc("GET /api/piles", a.requireAuth(a.listPiles))
	mux.HandleFunc("POST /api/piles", a.requireAuth(tenantManage(a.createPile)))
	mux.HandleFunc("PUT /api/piles/{id}", a.requireAuth(tenantManage(a.updatePile)))
	mux.HandleFunc("DELETE /api/piles/{id}", a.requireAuth(tenantManage(a.deletePile)))
	mux.HandleFunc("DELETE /api/guns/{id}", a.requireAuth(tenantManage(a.deleteGun)))
	mux.HandleFunc("POST /api/piles/import", a.requireAuth(tenantManage(a.importPiles)))
	mux.HandleFunc("GET /api/guns", a.requireAuth(a.listGuns))
	mux.HandleFunc("GET /api/gun/by-token", a.requireAuth(a.gunByToken))
	mux.HandleFunc("GET /api/guns/{id}/qrcode", a.requireAuth(tenantManage(a.gunQrcode)))

	mux.HandleFunc("GET /api/platform/config", a.requireAuth(requireRoles("super")(a.getPlatformConfig)))
	mux.HandleFunc("PUT /api/platform/config", a.requireAuth(requireRoles("super")(a.putPlatformConfig)))

	mux.HandleFunc("GET /api/wallets", a.requireAuth(tenantManage(a.listWallets)))
	mux.HandleFunc("GET /api/ledgers", a.requireAuth(tenantManage(a.listLedgers)))
	mux.HandleFunc("POST /api/wallet/recharge", a.requireAuth(tenantAdmin(a.recharge)))
	mux.HandleFunc("POST /api/wallet/refund", a.requireAuth(tenantAdmin(a.refund)))
	mux.HandleFunc("GET /api/my/wallet", a.requireAuth(a.myWallet))
	mux.HandleFunc("GET /api/my/wallets", a.requireAuth(a.myWallets))
	mux.HandleFunc("GET /api/my/ledgers", a.requireAuth(a.myLedgers))
	mux.HandleFunc("GET /api/my/orders", a.requireAuth(a.listOrders))
	mux.HandleFunc("GET /api/my/charging", a.requireAuth(a.myChargingOrders))
	mux.HandleFunc("GET /api/my/reservations", a.requireAuth(a.listReservations))

	mux.HandleFunc("GET /api/reservations", a.requireAuth(a.listReservations))
	mux.HandleFunc("POST /api/reservations", a.requireAuth(a.createReservation))
	mux.HandleFunc("POST /api/reservations/{id}/cancel", a.requireAuth(a.cancelReservation))
	mux.HandleFunc("POST /api/charge/start", a.requireAuth(a.startCharge))
	mux.HandleFunc("POST /api/charge/stop", a.requireAuth(a.stopCharge))
	mux.HandleFunc("GET /api/orders", a.requireAuth(a.listOrders))
	mux.HandleFunc("POST /api/orders/{id}/settle", a.requireAuth(tenantManage(a.manualSettle)))
	mux.HandleFunc("POST /api/orders/{id}/refund", a.requireAuth(tenantAdmin(a.refundOrder)))

	mux.HandleFunc("GET /api/smtp", a.requireAuth(tenantAdmin(a.getSMTP)))
	mux.HandleFunc("PUT /api/smtp", a.requireAuth(tenantAdmin(a.putSMTP)))
	mux.HandleFunc("GET /api/notifications", a.requireAuth(a.listNotifications))
	mux.HandleFunc("GET /api/messages", a.requireAuth(a.listMessages))
	mux.HandleFunc("GET /api/messages/unread-count", a.requireAuth(a.countUnreadMessages))
	mux.HandleFunc("POST /api/messages/read", a.requireAuth(a.markMessagesRead))

	// 报表与导出：对账能力的最低要求。
	mux.HandleFunc("GET /api/dashboard/stats", a.requireAuth(a.dashboardStats))
	mux.HandleFunc("GET /api/reports/orders", a.requireAuth(a.ordersReport))
	mux.HandleFunc("GET /api/reports/reconciliation", a.requireAuth(a.reconciliationReport))
	mux.HandleFunc("GET /api/orders/export", a.requireAuth(a.exportOrders))
	mux.HandleFunc("GET /api/ledgers/export", a.requireAuth(a.exportLedgers))
	mux.HandleFunc("GET /api/reports/reconciliation/export", a.requireAuth(a.exportReconciliation))

	// 审计日志与告警中心：运营与审计的可查证性。
	mux.HandleFunc("GET /api/audit-logs", a.requireAuth(requireRoles("super", "tenant_admin")(a.listAuditLogs)))
	mux.HandleFunc("GET /api/alerts", a.requireAuth(a.listAlerts))
	mux.HandleFunc("POST /api/alerts/{id}/ack", a.requireAuth(tenantManage(a.ackAlert)))

	// 桩屏与平台账单差异（order_anomalies）：运营对账出口。
	// 异常表本身没有 tenant_id，接口内部 JOIN orders 做租户隔离。
	mux.HandleFunc("GET /api/anomalies", a.requireAuth(tenantManage(a.listAnomalies)))

	// 设备远程指令：协议早已实现（0x92 重启 / 0x58 计费模型），
	// 但此前没有任何调用入口与查询接口，运营用不上。
	mux.HandleFunc("GET /api/device-commands", a.requireAuth(tenantManage(a.listDeviceCommands)))
	mux.HandleFunc("POST /api/piles/{id}/command", a.requireAuth(tenantManage(a.sendPileCommand)))

	// 用户自助注册与密码找回：现场最常见的「用户说登不进去」。
	//
	// register / password/reset 是公开端点（用户自己操作），
	// 但**签发验证码**的接口仅超管可调用 ——
	// 口令哈希在全局主档里，若租户管理员能为任意手机号签发改密码，
	// 就能改掉别的租户用户的口令，等于绕过租户隔离。
	mux.HandleFunc("POST /api/register", a.register)
	mux.HandleFunc("POST /api/register/code", a.requireAuth(requireRoles("super")(a.requestRegisterCode)))
	mux.HandleFunc("POST /api/password/reset", a.resetPasswordByCode)
	mux.HandleFunc("POST /api/password/reset/code", a.requireAuth(requireRoles("super")(a.requestResetCode)))

	mux.HandleFunc("/", a.static())

	return a.recoverMW(a.requestID(a.securityHeaders(a.cors(mux))))
}

// recoverMW 捕获处理函数里的 panic，避免整条连接被粗暴断开。
//
// 没有它时：一次 nil 指针或越界切片会让 net/http 直接关闭连接，
// 客户端只看到「Empty reply from server」，而日志里只有一行
// "http: panic serving ..." 缺少请求路径与堆栈定位信息。
//
// 这里把 panic 转成 500 + 统一文案，同时把堆栈完整写进日志。
func (a *App) recoverMW(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				a.logf("panic on %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
				defer func() { _ = recover() }()
				writeJSON(w, http.StatusInternalServerError, nil)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requestID 为每个请求分配一个唯一 ID，并回写到响应头与日志上下文。
//
// 用途：一次充电要穿过 API → 调度器 → 设备网关 → 通知四条链路，
// 没有 request id 就无法把同一次操作的日志串起来。
func (a *App) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if id == "" || len(id) > 64 {
			id = newRequestID()
		}
		w.Header().Set("X-Request-Id", id)
		r = r.WithContext(contextWithRequestID(r.Context(), id))
		next.ServeHTTP(w, r)
	})
}

// newRequestID 生成一个随机请求 ID。
//
// 用 crypto/rand 而不是时间戳：请求 ID 会出现在响应头里，
// 时间戳可预测没有实际风险，但既然要做就别做得太随意。
func newRequestID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "req-" + itoa(int(time.Now().UnixNano()%1000000))
	}
	return hex.EncodeToString(b)
}

// securityHeaders 下发基础安全响应头。
//
// 此前只有 X-Content-Type-Options / X-Frame-Options / Referrer-Policy 三项，
// 缺 CSP（脚本注入面没有约束）、HSTS（明文传输可被降级）与
// Permissions-Policy（浏览器特性可被滥用）。
func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "geolocation=(self), camera=(), microphone=(), payment=()")
		// CSP：默认拒绝一切来源，只放开同源的静态资源与 API。
		// 'unsafe-inline' 仅对 style 放开（Vue 的 scoped style 会内联到 <style> 块），
		// script 不放开，避免 XSS 注入被 CSP 拦下。
		h.Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
				"img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; "+
				"object-src 'none'; base-uri 'self'; frame-ancestors 'self'; form-action 'self'")
		// HSTS 只在 HTTPS 下有意义；HTTP 部署时浏览器会忽略它，
		// 因此无条件下发不会造成问题（浏览器仅在 HTTPS 响应上生效）。
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		next.ServeHTTP(w, r)
	})
}

// cors 处理跨域与基础安全响应头。
//
// 策略（与早期实现的差异很重要）：
//   - CORS_ORIGIN 配置了白名单 → 只允许白名单内的来源，且带凭据；
//   - CORS_ALLOW_ALL=true → 显式放开 *（仅限内网自用）；
//   - 两者都没配置 → **默认拒绝一切跨域**：不下发
//     Access-Control-Allow-Origin，浏览器直接拦掉跨域请求。
//
// 早期实现是「CORS_ORIGIN 留空即 allowAll」，任意站点都能跨域调用 API；
// token 一旦泄漏到前端存储，恶意页面可直接读写数据。
// 「默认安全」比「默认方便」重要：真需要跨域时显式配置即可。
func (a *App) cors(next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, o := range strings.Split(a.Cfg.CORSOrigin, ",") {
		if o = strings.TrimSpace(o); o != "" {
			allowed[o] = true
		}
	}
	allowAll := a.Cfg.CORSAllowAll

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		switch {
		case allowAll:
			w.Header().Set("Access-Control-Allow-Origin", "*")
		case origin != "" && allowed[origin]:
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		// Vary 必须始终带上：否则代理缓存会把某个来源的
		// Access-Control-Allow-Origin 头串给其它来源。
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Max-Age", "600")

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) static() http.HandlerFunc {
	adminRoot := http.Dir(a.Cfg.StaticDir)
	mobileRoot := http.Dir(a.Cfg.MobileDir)
	adminFiles := http.FileServer(adminRoot)
	mobileFiles := http.StripPrefix("/m", http.FileServer(mobileRoot))
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/m" || strings.HasPrefix(r.URL.Path, "/m/") {
			sub := strings.TrimPrefix(r.URL.Path, "/m")
			if sub == "" {
				sub = "/"
			}
			if fileExists(a.Cfg.MobileDir, sub) {
				// mobileFiles 已用 http.StripPrefix("/m", ...) 去掉前缀，
				// 直接传原始请求即可；若再把 URL.Path 设为 sub 会造成重复去前缀 → 404。
				mobileFiles.ServeHTTP(w, r)
				return
			}
			if strings.Contains(filepath.Base(sub), ".") {
				http.NotFound(w, r)
				return
			}
			serveIndex(w, mobileRoot)
			return
		}
		if r.URL.Path == "/" || fileExists(a.Cfg.StaticDir, r.URL.Path) {
			adminFiles.ServeHTTP(w, r)
			return
		}
		if strings.Contains(filepath.Base(r.URL.Path), ".") {
			http.NotFound(w, r)
			return
		}
		serveIndex(w, adminRoot)
	}
}

func serveIndex(w http.ResponseWriter, root http.Dir) {
	f, err := root.Open("/index.html")
	if err != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, "<h1>ChargingHub</h1><p>前端尚未构建。请运行 npm run build。</p>")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.Copy(w, f)
}

// fileExists 判断静态根目录下是否存在该文件。
//
// 安全要点：路径必须规范化并确认落在 root 之内。
// 早期实现是 filepath.Clean(strings.TrimPrefix(path,"/")) 之后直接 Join，
// 于是 "/../../etc/passwd" 会被 Clean 成 "../../etc/passwd"，
// Join 后指向 root 之外的任意路径 —— 配合 200/404 的响应差异，
// 未认证的访问者可以用二分探测的方式枚举宿主机任意文件是否存在
// （路径存在性预言机）。这类信息在渗透测试里直接等同于文件读取的前置侦察。
//
// 现在统一走 safeJoin：先 Abs 化 root，再验证目标路径仍在 root 之下，
// 否则一律当作「不存在」。
func fileExists(root, path string) bool {
	_, ok := safeJoin(root, path)
	return ok
}

// safeJoin 把 URL 路径安全地拼到根目录下。
//
// 返回 (绝对路径, 是否落在 root 内)。落在 root 外时 ok=false，
// 调用方应当按「不存在」处理。
func safeJoin(root, path string) (string, bool) {
	clean := filepath.Clean("/" + strings.TrimPrefix(path, "/"))
	if clean == "/" || clean == "." {
		return "", false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	full := filepath.Join(absRoot, filepath.FromSlash(clean))
	// filepath.Join 已经消解了 ..，这里再确认一次结果确实在 root 之下。
	// 用 filepath.Rel 判断前缀，避免 ".." 前缀与路径名巧合造成的误判。
	rel, err := filepath.Rel(absRoot, full)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if _, err = os.Stat(full); err != nil {
		return "", false
	}
	return full, true
}
