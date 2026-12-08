package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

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
	mux.HandleFunc("GET /api/stations/{id}/tariffs", a.requireAuth(a.getStationTariffs))
	mux.HandleFunc("GET /api/piles", a.requireAuth(a.listPiles))
	mux.HandleFunc("POST /api/piles", a.requireAuth(tenantManage(a.createPile)))
	mux.HandleFunc("PUT /api/piles/{id}", a.requireAuth(tenantManage(a.updatePile)))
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
	mux.HandleFunc("GET /api/my/reservations", a.requireAuth(a.listReservations))

	mux.HandleFunc("GET /api/reservations", a.requireAuth(a.listReservations))
	mux.HandleFunc("POST /api/reservations", a.requireAuth(a.createReservation))
	mux.HandleFunc("POST /api/reservations/{id}/cancel", a.requireAuth(a.cancelReservation))
	mux.HandleFunc("POST /api/charge/start", a.requireAuth(a.startCharge))
	mux.HandleFunc("POST /api/charge/stop", a.requireAuth(a.stopCharge))
	mux.HandleFunc("GET /api/orders", a.requireAuth(a.listOrders))
	mux.HandleFunc("POST /api/orders/{id}/settle", a.requireAuth(tenantManage(a.manualSettle)))

	mux.HandleFunc("GET /api/smtp", a.requireAuth(tenantAdmin(a.getSMTP)))
	mux.HandleFunc("PUT /api/smtp", a.requireAuth(tenantAdmin(a.putSMTP)))
	mux.HandleFunc("GET /api/notifications", a.requireAuth(a.listNotifications))

	// 报表与导出：对账能力的最低要求。
	mux.HandleFunc("GET /api/dashboard/stats", a.requireAuth(a.dashboardStats))
	mux.HandleFunc("GET /api/reports/orders", a.requireAuth(a.ordersReport))
	mux.HandleFunc("GET /api/reports/reconciliation", a.requireAuth(a.reconciliationReport))
	mux.HandleFunc("GET /api/orders/export", a.requireAuth(a.exportOrders))
	mux.HandleFunc("GET /api/ledgers/export", a.requireAuth(a.exportLedgers))
	mux.HandleFunc("GET /api/reports/reconciliation/export", a.requireAuth(a.exportReconciliation))

	mux.HandleFunc("/", a.static())

	return a.cors(mux)
}

// cors 处理跨域与基础安全响应头。
//
// 此前固定返回 Access-Control-Allow-Origin: *，任意站点都能跨域调用 API；
// 若 token 泄漏到前端存储，恶意页面可直接读写数据。改为可配白名单：
// 设置 CORS_ORIGIN（逗号分隔）后只允许这些来源；未设置时保持不限制
// （内网自用场景），但会带上 Vary 头避免缓存串味。
func (a *App) cors(next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, o := range strings.Split(a.Cfg.CORSOrigin, ",") {
		if o = strings.TrimSpace(o); o != "" {
			allowed[o] = true
		}
	}
	allowAll := len(allowed) == 0

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		switch {
		case allowAll:
			w.Header().Set("Access-Control-Allow-Origin", "*")
		case origin != "" && allowed[origin]:
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")

		// 基础安全响应头：防点击劫持、防 MIME 嗅探、限制引用来源。
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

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

func fileExists(root, path string) bool {
	clean := filepath.Clean(strings.TrimPrefix(path, "/"))
	if clean == "." || clean == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(root, clean))
	return err == nil
}
