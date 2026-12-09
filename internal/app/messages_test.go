package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestUnreadCountIsNotPageScoped 回归：站内信未读数必须是**全量**未读，
// 而不是当前页里的未读。
//
// 早期实现只在翻页结果（limit 50）里数 read_at=='' 的行，
// 于是用户有 80 条未读时红点永远显示 50 —— 看起来像「消息读完了」，
// 用户会彻底不再关心站内信，余额预警 / 退款通知也就没人看了。
func TestUnreadCountIsNotPageScoped(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()

	// 造 120 条未读 + 1 条已读。列表接口默认一页 50 条。
	for i := 1; i <= 120; i++ {
		_, _ = db.Exec(`INSERT INTO messages(tenant_id,user_id,title,body,read_at,created_at)
			VALUES(1,1,?,?,'','2026-01-01T00:00:00Z')`,
			fmt.Sprintf("消息 %d", i), "正文")
	}
	_, _ = db.Exec(`INSERT INTO messages(tenant_id,user_id,title,body,read_at,created_at)
		VALUES(1,1,'已读消息','正文','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	sess := Session{Role: "user", UserID: 1, TenantID: 1, TenantUserID: 1}

	req := httptest.NewRequest(http.MethodGet, "/api/messages", nil)
	req = req.WithContext(contextWith(req, sess))
	rr := httptest.NewRecorder()
	a.listMessages(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var res struct {
		Items  []map[string]any `json:"items"`
		Unread int              `json:"unread"`
	}
	if err := json.Unmarshal(messagesData(t, rr.Body.Bytes()), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 50 {
		t.Fatalf("第一页应返回 50 条，实际 %d 条（body=%s）", len(res.Items), rr.Body.String())
	}
	if res.Unread != 120 {
		t.Fatalf("未读数必须统计全量：期望 120，实际 %d", res.Unread)
	}

	// 轻量计数接口同样必须是全量。
	req2 := httptest.NewRequest(http.MethodGet, "/api/messages/unread-count", nil)
	req2 = req2.WithContext(contextWith(req2, sess))
	rr2 := httptest.NewRecorder()
	a.countUnreadMessages(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr2.Code, rr2.Body.String())
	}
	var res2 struct {
		Unread int `json:"unread"`
	}
	if err := json.Unmarshal(messagesData(t, rr2.Body.Bytes()), &res2); err != nil {
		t.Fatal(err)
	}
	if res2.Unread != 120 {
		t.Fatalf("unread-count 接口必须返回全量未读：期望 120，实际 %d", res2.Unread)
	}
}

// messagesData 拆出统一响应包装里的 data 段。
func messagesData(t *testing.T, body []byte) []byte {
	t.Helper()
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	if env.Data == nil {
		t.Fatalf("响应缺少 data 段: %s", string(body))
	}
	return env.Data
}

// TestUnreadCountRespectsScope 未读数必须遵守可见范围：
// 普通用户只看自己的，租户管理员看本租户的，超管看全部。
func TestUnreadCountRespectsScope(t *testing.T) {
	db := newFundsTestDB(t)
	defer db.Close()
	_, _ = db.Exec(`INSERT INTO users(id,phone,name,role,status) VALUES(2,'13800000002','李四','user','active')`)
	_, _ = db.Exec(`INSERT INTO tenants(id,name,status,created_at) VALUES(2,'租户2','active','2026-01-01T00:00:00Z')`)

	// 用户1（租户1）1 条；用户2（租户2）2 条。
	_, _ = db.Exec(`INSERT INTO messages(tenant_id,user_id,title,body,read_at,created_at)
		VALUES(1,1,'a','b','','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO messages(tenant_id,user_id,title,body,read_at,created_at)
		VALUES(2,2,'c','d','','2026-01-01T00:00:00Z')`)
	_, _ = db.Exec(`INSERT INTO messages(tenant_id,user_id,title,body,read_at,created_at)
		VALUES(2,2,'e','f','','2026-01-01T00:00:00Z')`)

	a := &App{DB: db}
	count := func(s Session) int {
		req := httptest.NewRequest(http.MethodGet, "/api/messages/unread-count", nil)
		req = req.WithContext(contextWith(req, s))
		rr := httptest.NewRecorder()
		a.countUnreadMessages(rr, req)
		var res struct {
			Unread int `json:"unread"`
		}
		if err := json.Unmarshal(messagesData(t, rr.Body.Bytes()), &res); err != nil {
			t.Fatal(err)
		}
		return res.Unread
	}
	if got := count(Session{Role: "user", UserID: 1, TenantID: 1}); got != 1 {
		t.Fatalf("普通用户应只看到自己的 1 条，实际 %d", got)
	}
	if got := count(Session{Role: "tenant_admin", TenantID: 1}); got != 1 {
		t.Fatalf("租户管理员应看到本租户 1 条，实际 %d", got)
	}
	if got := count(Session{Role: "super"}); got != 3 {
		t.Fatalf("超管应看到全部 3 条，实际 %d", got)
	}
}
