package app

import (
	"database/sql"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	DeviceID string `json:"deviceId"`
	TenantID int64  `json:"tenantId"`
}

// tenantRoleRank 用于未指定 tenantId 时自动选择主租户：管理员优先，其次操作员，最后充电用户。
func tenantRoleRank(role string) int {
	switch role {
	case "tenant_admin":
		return 0
	case "operator":
		return 1
	case "user":
		return 2
	default:
		return 3
	}
}

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	var req loginReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeErr(w, fail(400, "用户名或密码不能为空"))
		return
	}
	if req.DeviceID == "" {
		req.DeviceID = "unknown"
	}

	// 登录限流：账号维度（防定向爆破）+ IP 维度（防喷洒攻击）。
	// 必须在查库之前判定，锁定期间直接拒绝，不再消耗 bcrypt 与数据库查询。
	loginKey := normalizeLoginKey(req.Username)
	ip := a.clientIP(r)
	if blocked, remain := a.checkLoginAllowed(loginKey, ip); blocked {
		a.logf("login rejected reason=locked user=%s ip=%s remain=%ds", req.Username, ip, remain)
		a.auditRequest(r, auditLoginFailed, "login:"+loginKey, "locked, remain="+itoa(remain)+"s")
		writeErr(w, fail(429, loginLockedMessage(remain)))
		return
	}

	var userID int64
	var hash, role, status, phone, email, name string
	// 登录标识解析：手机号与邮箱**分别**精确查询。
	//
	// 早期实现是 `WHERE phone=? OR email=? LIMIT 1` —— 一条 OR 同时匹配两个字段，
	// 命中哪一行完全取决于 SQLite 的执行计划：
	//   - 某人的邮箱恰好等于另一个人的手机号 → 登录到别人账号；
	//   - 邮箱在旧库里重复（users.email 原本没有唯一约束）→ 同样登录到别人账号。
	//
	// 现在两边各查一次：
	//   - 只命中一侧 → 用那一侧（正常情况）；
	//   - 两侧命中同一账号 → 用它（手机号与邮箱都属于该账号）；
	//   - 两侧命中**不同**账号 → 拒绝登录。
	//     此时输入既是一个账号的邮箱、又是另一个账号的手机号，
	//     无法判断用户想登录哪个 —— 宁可不放行，也不能放行到错误账号。
	var byPhoneID, byEmailID int64
	var byPhoneHash, byEmailHash string
	var byPhoneRole, byEmailRole, byPhoneStatus, byEmailStatus string
	var byPhonePhone, byEmailPhone, byPhoneEmail, byEmailEmail, byPhoneName, byEmailName string

	var phoneErr, emailErr error
	var err error
	phoneErr = a.DB.QueryRow(`SELECT id,password_hash,role,status,phone,email,name FROM users WHERE phone=?`,
		req.Username).Scan(&byPhoneID, &byPhoneHash, &byPhoneRole, &byPhoneStatus, &byPhonePhone, &byPhoneEmail, &byPhoneName)
	emailErr = a.DB.QueryRow(`SELECT id,password_hash,role,status,phone,email,name FROM users WHERE email=? AND email<>''`,
		req.Username).Scan(&byEmailID, &byEmailHash, &byEmailRole, &byEmailStatus, &byEmailPhone, &byEmailEmail, &byEmailName)

	switch {
	case phoneErr == nil && emailErr == nil && byPhoneID != byEmailID:
		// 输入同时是某个账号的邮箱和另一个账号的手机号：无法判定意图，拒绝。
		// 这条路径对攻击者而言与「密码错误」是同一种失败，同样要计入失败计数。
		// 仍要走一次 bcrypt（hash 为空 → 比对假哈希），
		// 否则本分支耗时与「账号不存在」分支不同，会泄露歧义输入的存在性。
		verifyLoginPassword("", req.Password)
		a.recordLoginFailure(loginKey, ip)
		a.auditRequest(r, auditLoginFailed, "login:"+loginKey, "ambiguous identifier")
		writeErr(w, fail(401, "账号或密码错误"))
		return
	case phoneErr == nil:
		userID, hash, role, status = byPhoneID, byPhoneHash, byPhoneRole, byPhoneStatus
		phone, email, name = byPhonePhone, byPhoneEmail, byPhoneName
	case emailErr == nil:
		userID, hash, role, status = byEmailID, byEmailHash, byEmailRole, byEmailStatus
		phone, email, name = byEmailPhone, byEmailEmail, byEmailName
	default:
		// 账号不存在：hash 为空，verifyLoginPassword 会走一次等价耗时的假哈希比对，
		// 让本分支与「密码错误」的响应时间不可区分（消除账号枚举侧信道）。
		// 绝不能在这里直接 return —— 提前返回会让本分支快上百倍。
		verifyLoginPassword("", req.Password)
		a.recordLoginFailure(loginKey, ip)
		a.auditRequest(r, auditLoginFailed, "login:"+loginKey, "unknown account")
		writeErr(w, fail(401, "账号或密码错误"))
		return
	}
	// 校验口令。账号被停用时同样执行完整比对，
	// 否则「停用账号」会因提前返回而比「正常账号」快，泄露账号存在性。
	passwordOK := verifyLoginPassword(hash, req.Password)
	if !passwordOK || status != "active" {
		a.recordLoginFailure(loginKey, ip)
		reason := "wrong password"
		if passwordOK && status != "active" {
			reason = "account disabled"
		}
		a.auditRequest(r, auditLoginFailed, "login:"+loginKey, reason)
		writeErr(w, fail(401, "账号或密码错误"))
		return
	}
	// 登录成功：清零该账号的失败计数。
	// 不清 IP 维度的计数 —— 那代表「这个 IP 在乱试口令」，
	// 一次成功登录不该把整个 IP 的失败痕迹洗掉。
	a.clearLoginFailures(loginKey)

	tenantID, tenantUserID, effectiveRole := int64(0), int64(0), role
	if role != "super" {
		rows, qerr := a.DB.Query(`SELECT id,tenant_id,role FROM tenant_users WHERE user_id=? AND status='active'`, userID)
		if qerr != nil {
			writeErr(w, qerr)
			return
		}
		type link struct {
			id, tid int64
			role    string
		}
		var links []link
		for rows.Next() {
			var l link
			if err = rows.Scan(&l.id, &l.tid, &l.role); err != nil {
				break
			}
			links = append(links, l)
		}
		rows.Close()
		if err != nil {
			writeErr(w, err)
			return
		}
		if len(links) == 0 {
			writeErr(w, fail(403, "账号未关联任何租户"))
			return
		}
		var chosen *link
		if req.TenantID > 0 {
			for i := range links {
				if links[i].tid == req.TenantID {
					chosen = &links[i]
					break
				}
			}
			if chosen == nil {
				writeErr(w, fail(403, "账号不属于该租户"))
				return
			}
		} else {
			// 登录页不展示租户 ID：多租户账号自动进入优先级最高的租户。
			chosen = &links[0]
			for i := 1; i < len(links); i++ {
				candidate, current := &links[i], chosen
				cr, cu := tenantRoleRank(candidate.role), tenantRoleRank(current.role)
				if cr < cu || (cr == cu && candidate.tid < current.tid) {
					chosen = candidate
				}
			}
		}
		tenantID, tenantUserID, effectiveRole = chosen.tid, chosen.id, chosen.role
		// 租户被停用后不允许登录：运营停用租户（欠费停服等）若仍能登录开充，
		// 停用动作形同虚设。超管不受影响（不受任何租户状态约束）。
		if err = a.tenantActive(tenantID); err != nil {
			writeErr(w, err)
			return
		}
	}

	a.mu.Lock()
	// 同设备免踢：同设备重复登录复用原会话，其他设备全部踢掉。
	if _, err = a.DB.Exec(`DELETE FROM sessions WHERE user_id=? AND device_id<>?`, userID, req.DeviceID); err != nil {
		a.mu.Unlock()
		writeErr(w, err)
		return
	}
	var token string
	err = a.DB.QueryRow(`SELECT token FROM sessions WHERE user_id=? AND device_id=? LIMIT 1`, userID, req.DeviceID).Scan(&token)
	expires := clock.Format2(clock.Now().Add(7 * 24 * time.Hour))
	if err == sql.ErrNoRows {
		token = randomHex(32)
		if token == "" {
			a.mu.Unlock()
			writeErr(w, fail(500, "随机数生成失败，请稍后重试"))
			return
		}
		_, err = a.DB.Exec(`INSERT INTO sessions(token,user_id,tenant_id,tenant_user_id,role,device_id,ip,ua,created_at,last_active,expires_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`, token, userID, tenantID, tenantUserID, effectiveRole, req.DeviceID,
			r.RemoteAddr, r.UserAgent(), now(), now(), expires)
	} else if err == nil {
		_, err = a.DB.Exec(`UPDATE sessions SET tenant_id=?,tenant_user_id=?,role=?,last_active=?,expires_at=? WHERE token=?`,
			tenantID, tenantUserID, effectiveRole, now(), expires, token)
	}
	a.mu.Unlock()
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"token": token, "role": effectiveRole, "tenantId": tenantID,
		"user": map[string]any{"id": userID, "phone": phone, "email": email, "name": name},
	})
	// 登录成功也要入审计：出安全事件时需要知道「谁在什么时间登录过」。
	a.auditRequest(r, auditLogin, "user:"+itoa64(userID),
		"role="+effectiveRole+" tenant="+itoa64(tenantID))
}

func (a *App) me(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	var phone, email, name string
	if err := a.DB.QueryRow(`SELECT phone,email,name FROM users WHERE id=?`, s.UserID).Scan(&phone, &email, &name); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"role": s.Role, "tenantId": s.TenantID,
		"user": map[string]any{"id": s.UserID, "phone": phone, "email": email, "name": name},
	})
}

func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	_, _ = a.DB.Exec(`DELETE FROM sessions WHERE token=?`, s.Token)
	a.auditRequest(r, auditLogout, "user:"+itoa64(s.UserID), "")
	writeJSON(w, http.StatusOK, true)
}

type userReq struct {
	Phone        string `json:"phone"`
	Email        string `json:"email"`
	Password     string `json:"password"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	TenantID     int64  `json:"tenantId"`
	Status       string `json:"status"`
	ConfirmPhone string `json:"confirmPhone"`
}

// emailTakenBy 检查邮箱是否已被**其他**账号占用。
//
// users.email 现在有部分唯一索引（非空才唯一），写入冲突会直接抛 SQLite
// 约束错误 → 500 + 内部 SQL 原文回显。写之前先查一次，把冲突转成
// 409 + 明确文案，运营一眼就知道是哪个字段撞了。
//
// excludeUserID 为 0 表示新增（不排除任何已有账号）。
func (a *App) emailTakenBy(email string, excludeUserID int64) (bool, error) {
	email = strings.TrimSpace(email)
	if email == "" {
		return false, nil
	}
	var n int
	err := a.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE email=? AND id<>?`, email, excludeUserID).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (a *App) createUser(w http.ResponseWriter, r *http.Request) {
	var req userReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Phone = strings.TrimSpace(req.Phone)
	if req.Phone == "" {
		writeErr(w, fail(400, "手机号不能为空"))
		return
	}
	s := current(r)
	tenantID := s.TenantID
	role := "user"
	if s.Role == "super" {
		if req.TenantID <= 0 {
			writeErr(w, fail(400, "请指定租户"))
			return
		}
		// 必须先确认租户真实存在。
		// 否则 tenant_users 会插进一条指向不存在租户的关联：
		// 有外键约束时这是一条 FOREIGN KEY 失败（500，用户看不懂），
		// 没有外键约束时则是一条永远查不出来的孤儿关联。
		// 两种都不是「租户不存在」该有的样子。
		var tenantName string
		if err := a.DB.QueryRow(`SELECT name FROM tenants WHERE id=?`, req.TenantID).Scan(&tenantName); err != nil {
			if isNoRows(err) {
				writeErr(w, fail(404, "指定的租户不存在"))
				return
			}
			writeErr(w, err)
			return
		}
		tenantID = req.TenantID
		if req.Role == "tenant_admin" || req.Role == "user" || req.Role == "operator" {
			// operator 是独立角色（P1-20）：可操作设备/订单，但不能充值退款、
			// 不能改租户配置。此前它被静默归一成 tenant_admin，
			// 导致「谁都能充值退款」的实际权限远大于配置上的角色定义。
			role = req.Role
		}
	}

	var userID int64
	existingUser := false
	// globalRole 是目标手机号对应账号的**全局**角色。
	//
	// 为什么要取：平台超管是全局主档里的 role='super'，不属于任何租户。
	// 早期实现只看 tenant_users 里的关联数，而超管的关联数恒为 0
	// → 「二次确认」整段被跳过 → 任何租户管理员都能把平台超管拉进自己租户，
	// 之后该超管账号就能以租户身份登录（甚至拿到 tenant_admin 角色）。
	//
	// 用 sql.NullString 读取：users.role 允许为 NULL（历史数据 / 手工导入的行），
	// 直接 Scan 到 string 会在遇到 NULL 时报「converting NULL to string is unsupported」。
	globalRole := ""
	var roleNull sql.NullString
	var selfRegistered int
	err := a.DB.QueryRow(`SELECT id,role,self_registered FROM users WHERE phone=?`, req.Phone).
		Scan(&userID, &roleNull, &selfRegistered)
	if roleNull.Valid {
		globalRole = roleNull.String
	}
	if err == sql.ErrNoRows {
		if req.Password == "" {
			writeErr(w, fail(400, "首次创建用户必须设置密码"))
			return
		}
		// 口令强度：创建路径此前完全绕过校验，只有改密/重置才校验。
		// 结果是「新建账号用运营随手敲的弱口令，改过的账号才是强口令」，
		// 安全性取决于用户走哪条路。创建路径必须与改密路径同标准。
		if err = validatePasswordStrength(req.Password); err != nil {
			writeErr(w, err)
			return
		}
		// 新建账号时邮箱也要查重：users.email 有非空唯一索引，
		// 直接写入冲突会抛 SQLite 约束错误（500）。
		taken, terr := a.emailTakenBy(req.Email, 0)
		if terr != nil {
			writeErr(w, terr)
			return
		}
		if taken {
			writeErr(w, fail(409, "该邮箱已被其他账号使用"))
			return
		}
		hash, herr := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
		if herr != nil {
			writeErr(w, herr)
			return
		}
		res, ierr := a.DB.Exec(`INSERT INTO users(phone,email,password_hash,name,role,status,created_at) VALUES(?,?,?,?,?,?,?)`,
			req.Phone, req.Email, string(hash), req.Name, "user", "active", now())
		if ierr != nil {
			writeErr(w, ierr)
			return
		}
		userID, _ = res.LastInsertId()
	} else if err != nil {
		writeErr(w, err)
		return
	} else {
		existingUser = true
	}

	// 平台级账号（role='super'）不得被拉入任何租户（P1-8）。
	//
	// 无论调用方是超管还是租户管理员，这条都成立：超管是平台级身份，
	// 把它挂到某个租户下会让同一份凭据同时拥有平台权限与租户权限，
	// 租户管理员也就能借「拉超管进租户」这条路径影响平台级数据。
	if globalRole == "super" {
		writeErr(w, fail(409, "该手机号是平台超管账号，不能加入租户"))
		return
	}

	// 跨租户复用已存在的手机号：必须是**平台超管**才能操作（P1-11）。
	//
	// 早期实现用「再打一遍手机号」作为确认。这不是所有权证明：
	// 手机号是公开信息（桩屏、二维码、账单上都有），攻击者只要知道
	// 别人的号码就能把它拉进自己租户，从而枚举出该用户的姓名与邮箱
	// （createUser 的响应会回显姓名），并让自己成为该用户在本租户的
	// 管理者。
	//
	// 现在的规则：
	//   - **自助注册账号**（self_registered=1，用户自己验证过手机号）：
	//     租户管理员可以直接挂到自己租户 —— 这正是自助注册要解决的场景，
	//     用户已经证明过手机号是自己的，运营只需要开通。
	//   - **其它已有账号**（平台创建 / 其它租户创建）：
	//     只有平台超管能操作。租户管理员拿到 403。
	if existingUser && current(r).Role != "super" && selfRegistered != 1 {
		writeErr(w, fail(403, "该手机号已是平台账号，不能由租户直接添加；请让用户自行注册或联系平台超管"))
		return
	}

	// 自助注册账号一旦被某个租户开通，就**锁定**在该租户。
	//
	// 否则「自助注册」会变成新的越权入口：任何租户管理员都能把一个
	// 已注册但尚未开通的用户拉到自己租户，成为其管理者。
	// 真正的跨租户迁移只能由平台超管执行。
	if existingUser && current(r).Role != "super" {
		var otherTenants int
		if err = a.DB.QueryRow(`SELECT COUNT(*) FROM tenant_users WHERE user_id=? AND tenant_id<>?`,
			userID, tenantID).Scan(&otherTenants); err != nil {
			writeErr(w, err)
			return
		}
		if otherTenants > 0 {
			writeErr(w, fail(403, "该用户已归属其它租户，跨租户开通需平台超管操作"))
			return
		}
	}

	// 已存在的用户才考虑改邮箱；改邮箱属于全局主档操作，
	// 非超管不得改动 —— 否则租户 A 的管理员能把租户 B 用户的邮箱改掉。
	if existingUser && req.Email != "" {
		if current(r).Role != "super" {
			// 租户开通自助注册账号时，前端表单里可能仍带着邮箱。
			// 邮箱是全局主档，租户无权改动 —— 但这不该把整个开通流程卡死，
			// 所以这里静默忽略输入的邮箱（不修改、不报错）。
			req.Email = ""
		} else {
			// 邮箱全局唯一：撞车时给出明确提示，而不是抛 SQLite 约束错误。
			taken, terr := a.emailTakenBy(req.Email, userID)
			if terr != nil {
				writeErr(w, terr)
				return
			}
			if taken {
				writeErr(w, fail(409, "该邮箱已被其他账号使用"))
				return
			}
			if _, uerr := a.DB.Exec(`UPDATE users SET email=? WHERE id=?`, req.Email, userID); uerr != nil {
				// 唯一索引冲突（并发下另一个请求先写入了同一邮箱）也回 409，
				// 不能落到 500 —— 那会让运营以为系统故障。
				if uniqueViolation(uerr) {
					writeErr(w, fail(409, "该邮箱已被其他账号使用"))
					return
				}
				writeErr(w, uerr)
				return
			}
		}
	}

	if _, err = a.DB.Exec(`INSERT OR IGNORE INTO tenant_users(tenant_id,user_id,role,status,created_at) VALUES(?,?,?,?,?)`,
		tenantID, userID, role, "active", now()); err != nil {
		writeErr(w, err)
		return
	}
	var tuID int64
	if err = a.DB.QueryRow(`SELECT id FROM tenant_users WHERE tenant_id=? AND user_id=?`, tenantID, userID).Scan(&tuID); err != nil {
		writeErr(w, err)
		return
	}
	// 建用户是权限授予源头，必须留痕。
	a.auditRequest(r, auditUser, "user:"+itoa64(userID),
		"created phone="+req.Phone+" role="+role+" tenant="+itoa64(tenantID))
	// 钱包不在建用户时创建，改为租户首次充值时按当前租户自动创建。
	writeJSON(w, http.StatusOK, map[string]any{"id": userID, "tenantUserId": tuID, "phone": req.Phone, "email": req.Email, "name": req.Name, "role": role})
}

func (a *App) listUsers(w http.ResponseWriter, r *http.Request) {
	s := current(r)
	keyword := "%" + r.URL.Query().Get("keyword") + "%"
	query := `SELECT u.id,u.phone,u.email,u.name,u.status,tu.role,tu.id,tu.tenant_id,COALESCE(t.name,''),COALESCE(w.balance_cents,0)
		FROM tenant_users tu JOIN users u ON u.id=tu.user_id
		LEFT JOIN tenants t ON t.id=tu.tenant_id
		LEFT JOIN wallets w ON w.tenant_user_id=tu.id AND w.tenant_id=tu.tenant_id
		WHERE (u.phone LIKE ? OR u.name LIKE ?)`
	args := []any{keyword, keyword}
	if s.Role != "super" {
		query += ` AND tu.tenant_id=?`
		args = append(args, s.TenantID)
	}
	// 分页：先取总数再取当页数据。
	// 总数单独查是因为带 JOIN 的 COUNT 与主查询的 WHERE 条件必须完全一致，
	// 复制一份 WHERE 容易走样（少一个条件 → 总数偏大，分页出现空页）。
	baseWhere := ` WHERE (u.phone LIKE ? OR u.name LIKE ?)`
	countQuery := `SELECT COUNT(*) FROM tenant_users tu JOIN users u ON u.id=tu.user_id
		LEFT JOIN tenants t ON t.id=tu.tenant_id
		LEFT JOIN wallets w ON w.tenant_user_id=tu.id AND w.tenant_id=tu.tenant_id` + baseWhere
	countArgs := []any{keyword, keyword}
	if s.Role != "super" {
		countQuery += ` AND tu.tenant_id=?`
		countArgs = append(countArgs, s.TenantID)
	}
	total := countRows(a.DB, countQuery, countArgs...)

	limit, offset := pageParams(r, 200, 1000)
	query += ` ORDER BY tu.id DESC LIMIT ? OFFSET ?`
	args = append(args, limit, offset)
	rows, err := a.DB.Query(query, args...)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id, tuID, tenantID, balance int64
		var phone, email, name, status, role, tenantName string
		if err = rows.Scan(&id, &phone, &email, &name, &status, &role, &tuID, &tenantID, &tenantName, &balance); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "tenantUserId": tuID, "phone": phone, "email": email,
			"name": name, "status": status, "role": role, "balanceCents": balance,
			"tenantId": tenantID, "tenantName": tenantName})
	}
	writePaged(w, total, limit, offset, out)
}

func (a *App) updateUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req userReq
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	// 状态取值域白名单（P2）。
	//
	// 此前 status 是任意字符串：写入 "Active"（大写 A）会让
	// `status != "active"` 的判定成立 → 用户被当成停用，
	// 但界面上显示的是一个谁也看不懂的值，且没有任何提示。
	// 停用账号的合法取值统一为 disabled / inactive。
	if req.Status != "" && !userStatuses[req.Status] {
		writeErr(w, fail(400, "用户状态取值非法（只能是 active / disabled / inactive）"))
		return
	}
	// 「未提交状态」与「显式提交状态」必须能区分：
	// 早期实现把空状态补成 active，于是任何一次编辑用户资料
	// 都会把已停用的用户重新启用。
	statusArg := req.Status
	if statusArg == "" {
		statusArg = "-"
	}
	s := current(r)
	// 非超管只能操作本租户关联的用户：先校验归属，避免越权改他人全局主档。
	if s.Role != "super" {
		var exists int64
		if err = a.DB.QueryRow(`SELECT id FROM tenant_users WHERE user_id=? AND tenant_id=?`, id, s.TenantID).Scan(&exists); err != nil {
			writeErr(w, fail(404, "用户不存在"))
			return
		}
	}
	// users 是全局主档：姓名/邮箱/状态被所有租户共享。
	// 若允许租户管理员改写，就会出现「租户 A 停用用户 → 该用户在租户 B 也无法登录」
	// 这类跨租户影响。因此全局字段仅超管可改；非超管只能改本租户的关联状态。
	globalWritable := s.Role == "super"
	if !globalWritable {
		if req.Email != "" || req.Name != "" {
			writeErr(w, fail(403, "姓名与邮箱为全局信息，仅平台超管可修改"))
			return
		}
	}
	if globalWritable {
		// 邮箱全局唯一：撞车时给出明确提示，而不是抛 SQLite 约束错误。
		if req.Email != "" {
			taken, terr := a.emailTakenBy(req.Email, id)
			if terr != nil {
				writeErr(w, terr)
				return
			}
			if taken {
				writeErr(w, fail(409, "该邮箱已被其他账号使用"))
				return
			}
		}
		// 状态为空时保持原状（statusArg='-' 表示不写）。
		if _, err = a.DB.Exec(`UPDATE users SET email=?,name=?,status=CASE WHEN ?='-' THEN status ELSE ? END WHERE id=?`,
			req.Email, req.Name, statusArg, statusArg, id); err != nil {
			if uniqueViolation(err) {
				writeErr(w, fail(409, "该邮箱已被其他账号使用"))
				return
			}
			writeErr(w, err)
			return
		}
	}
	if globalWritable {
		_, err = a.DB.Exec(`UPDATE tenant_users SET status=CASE WHEN ?='-' THEN status ELSE ? END WHERE user_id=?`,
			statusArg, statusArg, id)
	} else {
		_, err = a.DB.Exec(`UPDATE tenant_users SET status=CASE WHEN ?='-' THEN status ELSE ? END WHERE user_id=? AND tenant_id=?`,
			statusArg, statusArg, id, s.TenantID)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	// 停用（显式传入非 active 状态）才踢会话；
	// 未提交状态（statusArg='-'）时不能踢，否则「编辑用户备注」就把人踢了。
	if statusArg != "-" && statusArg != "active" {
		if globalWritable {
			_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
		} else {
			// 只踢掉本租户的会话，不影响该用户在其他租户的登录态。
			_, _ = a.DB.Exec(`DELETE FROM sessions WHERE user_id=? AND tenant_id=?`, id, s.TenantID)
		}
	}
	a.logf("user updated id=%d by role=%s tenant=%d status=%s", id, s.Role, s.TenantID, statusArg)
	a.auditRequest(r, auditUser, "user:"+itoa64(id), "status="+statusArg+" name="+req.Name)
	writeJSON(w, http.StatusOK, true)
}

// itoa64 把 int64 转成字符串（审计记录拼 target 用）。
func itoa64(v int64) string {
	return strconv.FormatInt(v, 10)
}

type tenantReq struct {
	Name          string `json:"name"`
	Status        string `json:"status"`
	AdminName     string `json:"adminName"`
	AdminPhone    string `json:"adminPhone"`
	AdminEmail    string `json:"adminEmail"`
	AdminPassword string `json:"adminPassword"`
}

func (a *App) listTenants(w http.ResponseWriter, r *http.Request) {
	total := countRows(a.DB, `SELECT COUNT(*) FROM tenants`)
	limit, offset := pageParams(r, 200, 1000)
	rows, err := a.DB.Query(`SELECT id,name,status,created_at FROM tenants ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var id int64
		var name, status, created string
		if err = rows.Scan(&id, &name, &status, &created); err != nil {
			writeErr(w, err)
			return
		}
		out = append(out, map[string]any{"id": id, "name": name, "status": status, "createdAt": created})
	}
	writePaged(w, total, limit, offset, out)
}

func (a *App) createTenant(w http.ResponseWriter, r *http.Request) {
	var req tenantReq
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.AdminPhone = strings.TrimSpace(req.AdminPhone)
	if req.Name == "" {
		writeErr(w, fail(400, "租户名称不能为空"))
		return
	}
	if req.AdminPhone == "" {
		writeErr(w, fail(400, "请填写管理员手机号（用于登录该租户）"))
		return
	}
	if strings.TrimSpace(req.AdminPassword) == "" {
		writeErr(w, fail(400, "请填写管理员初始密码"))
		return
	}
	// 口令强度：创建路径此前完全绕过校验。租户管理员是能登录后台、能充值退款
	// 的高权限账号，弱口令在这里的代价远高于普通充电用户。
	if err := validatePasswordStrength(req.AdminPassword); err != nil {
		writeErr(w, err)
		return
	}

	hash, herr := bcrypt.GenerateFromPassword([]byte(req.AdminPassword), bcrypt.DefaultCost)
	if herr != nil {
		writeErr(w, herr)
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	tx, err := a.DB.Begin()
	if err != nil {
		writeErr(w, err)
		return
	}
	defer tx.Rollback()

	res, err := tx.Exec(`INSERT INTO tenants(name,status,created_at) VALUES(?,?,?)`, req.Name, "active", now())
	if err != nil {
		writeErr(w, err)
		return
	}
	tenantID, _ := res.LastInsertId()

	// 管理员账号全局按手机号唯一；已存在则复用用户主档，仅在该租户下新建关联。
	var adminID int64
	err = tx.QueryRow(`SELECT id FROM users WHERE phone=?`, req.AdminPhone).Scan(&adminID)
	if err == sql.ErrNoRows {
		// 邮箱查重必须在同一事务内做：SQLite 单连接池下，
		// 事务未提交时另开连接查询会互相等待（死锁）。
		var taken int
		if req.AdminEmail != "" {
			if err = tx.QueryRow(`SELECT COUNT(*) FROM users WHERE email=?`, req.AdminEmail).Scan(&taken); err != nil {
				writeErr(w, err)
				return
			}
			if taken > 0 {
				writeErr(w, fail(409, "该邮箱已被其他账号使用"))
				return
			}
		}
		res, err = tx.Exec(`INSERT INTO users(phone,email,password_hash,name,role,status,created_at) VALUES(?,?,?,?,?,?,?)`,
			req.AdminPhone, req.AdminEmail, string(hash), req.AdminName, "user", "active", now())
		if err != nil {
			writeErr(w, err)
			return
		}
		adminID, _ = res.LastInsertId()
	} else if err != nil {
		writeErr(w, err)
		return
	} else if req.AdminEmail != "" {
		var taken int
		if err = tx.QueryRow(`SELECT COUNT(*) FROM users WHERE email=? AND id<>?`, req.AdminEmail, adminID).Scan(&taken); err != nil {
			writeErr(w, err)
			return
		}
		if taken > 0 {
			writeErr(w, fail(409, "该邮箱已被其他账号使用"))
			return
		}
		if _, uerr := tx.Exec(`UPDATE users SET email=? WHERE id=?`, req.AdminEmail, adminID); uerr != nil {
			if uniqueViolation(uerr) {
				writeErr(w, fail(409, "该邮箱已被其他账号使用"))
				return
			}
			writeErr(w, uerr)
			return
		}
	}

	if _, err = tx.Exec(`INSERT INTO tenant_users(tenant_id,user_id,role,status,created_at) VALUES(?,?,?,?,?)`,
		tenantID, adminID, "tenant_admin", "active", now()); err != nil {
		writeErr(w, err)
		return
	}
	if err = tx.Commit(); err != nil {
		writeErr(w, err)
		return
	}
	// 建租户会同时授予管理员权限，属于关键权限事件，必须留痕。
	a.auditRequest(r, auditTenant, "tenant:"+itoa64(tenantID),
		"created name="+req.Name+" admin="+req.AdminPhone)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": tenantID, "name": req.Name, "adminPhone": req.AdminPhone, "adminUserId": adminID,
	})
}

func (a *App) updateTenant(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		writeErr(w, err)
		return
	}
	var req tenantReq
	if err = decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	// 状态白名单 + 「未提交则保持原状」：租户停用是运营的关键动作，
	// 不能因为改了个名字就把停服状态冲掉。
	if req.Status != "" && !tenantStatuses[req.Status] {
		writeErr(w, fail(400, "租户状态取值非法（只能是 active / disabled / suspended）"))
		return
	}
	statusArg := req.Status
	if statusArg == "" {
		statusArg = "-"
	}
	nameArg := req.Name
	if nameArg == "" {
		nameArg = "-"
	}
	if _, err = a.DB.Exec(`UPDATE tenants SET name=CASE WHEN ?='-' THEN name ELSE ? END,
		status=CASE WHEN ?='-' THEN status ELSE ? END WHERE id=?`,
		nameArg, nameArg, statusArg, statusArg, id); err != nil {
		writeErr(w, err)
		return
	}
	a.auditRequest(r, auditTenant, "tenant:"+itoa64(id), "status="+statusArg)
	writeJSON(w, http.StatusOK, true)
}
