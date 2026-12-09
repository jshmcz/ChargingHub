package app

import (
	"fmt"
	"github.com/jshmcz/ChargingHub/internal/clock"
	"net/http"
	"strings"
)

// 平台级全局配置：目前只有对外域名 base_url，供二维码生成使用。
const configBaseURL = "base_url"

func (a *App) getConfig(key string) string {
	var v string
	if err := a.DB.QueryRow(`SELECT value FROM platform_configs WHERE key=?`, key).Scan(&v); err != nil {
		return ""
	}
	return v
}

func (a *App) setConfig(key, value string) error {
	_, err := a.DB.Exec(`INSERT INTO platform_configs(key,value,updated_at) VALUES(?,?,?)
		ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`,
		key, value, clock.NowString())
	return err
}

func (a *App) getPlatformConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"baseUrl": a.getConfig(configBaseURL),
	})
}

func (a *App) putPlatformConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaseURL string `json:"baseUrl"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	base := strings.TrimSpace(req.BaseURL)
	base = strings.TrimRight(base, "/")
	if base != "" && !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		writeErr(w, fail(400, "域名需以 http:// 或 https:// 开头"))
		return
	}
	if err := a.setConfig(configBaseURL, base); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"baseUrl": base})
}

// nextPileSeq 生成全局递增桩流水（10 位，不足补 0）。
//
// 早期实现是「SELECT 计数 → 加一 → UPSERT 写回」三步裸操作：
// 两个并发建桩请求会读到同一个计数、生成**相同的桩编号**，
// 后提交的那个撞上 piles.device_no 的唯一索引而失败，
// 表现为「新建充电桩偶发失败，重试一次又好了」——
// 而且失败的是唯一索引，用户完全不知道自己撞了什么。
//
// 现在用一条带 RETURNING 的原子 UPSERT：
// SQLite 在同一语句里完成「读 + 加 + 写」，并发调用会串行执行，
// 拿到的是严格递增且不重复的值。
func (a *App) nextPileSeq() (int64, error) {
	var seq int64
	err := a.DB.QueryRow(`
		INSERT INTO platform_configs(key,value,updated_at) VALUES('pile_seq','1',?)
		ON CONFLICT(key) DO UPDATE SET value=CAST(CAST(platform_configs.value AS INTEGER)+1 AS TEXT),
			updated_at=excluded.updated_at
		RETURNING CAST(value AS INTEGER)`, clock.NowString()).Scan(&seq)
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// makePileNo 按云快充 V1.6 标准生成 14 位桩编号：6 位区划码 + 8 位流水，
// 正好编码为登录帧中的 7 字节 BCD。
func makePileNo(areaCode string, seq int64) string {
	code := areaCode
	if len(code) != 6 {
		code = "000000"
	}
	return code + fmt.Sprintf("%08d", seq%100000000)
}

// makeGunCode 生成 16 位枪编号：14 位桩编号 + 2 位枪序号（从 01 开始）。
// 协议帧中的「枪号」为 1 字节 BCD，取这里末 2 位。
func makeGunCode(pileNo string, gunNo int) string {
	return fmt.Sprintf("%s%02d", pileNo, gunNo)
}
