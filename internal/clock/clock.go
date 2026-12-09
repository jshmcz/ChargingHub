// Package clock 提供平台统一的时间基准。
//
// 背景（审计 P2「本地时区字符串」）：
//
// 平台早期直接用 time.Now().Format(time.RFC3339) 写时间戳。这会把
// **运行环境的本地时区**烧进数据里：同一份代码在开发机（CST）上生成的
// 是 `2026-12-09T11:37:08+08:00`，在 Docker 容器里（默认 UTC）生成的却是
// `2026-12-09T03:37:08Z`。后果有三：
//
//  1. 字符串比较失真。SQLite 里所有时间比较都是**字符串字典序**，
//     而带偏移的 RFC3339 只有在偏移相同时字典序才等于时间序。
//     看板按「CST 的今天 0 点」筛 `start_at >= '2026-12-09T00:00:00+08:00'`，
//     而订单里存的是 `2026-12-09T03:37:08Z` —— 字典序比出来「大于」，
//     实际时间点却早了 8 小时，边界几小时的数据会被算错。
//  2. 换机器/换时区就换口径。数据库从 CST 机器迁到 UTC 机器后，
//     所有「今天」的统计口径会整体平移 8 小时。
//  3. 跨环境导入导出对不上。测试库里造的 `2026-12-09T11:37:08+08:00`
//     与生产库的 `2026-12-09T03:37:08Z` 无法用同一条件匹配。
//
// 现在的规则：**所有落库时间戳一律用 UTC，固定 `Z` 结尾**，
// 且格式固定到秒（`2006-01-02T15:04:05Z`）。
// 固定格式 + 固定时区 ⇒ 字典序恒等于时间序，所有 SQL 时间比较都成立。
//
// 自然日口径（「今天」「本月」）仍按 **CST（UTC+8）** 计算 ——
// 那是业务口径，与存储时区无关：运营看的是「东八区的今天」。
// 换算只发生在「业务日界 → UTC 存储串」这一步。
package clock

import "time"

// Format 是落库时间戳的唯一格式：UTC、秒精度、Z 结尾。
//
// 为什么不保留 RFC3339 的偏移部分：带偏移的字符串在字典序比较时
// 只有偏移相同才等于时间序，而偏移会随运行环境变化。统一成 Z 之后，
// `a <= b` 与 `a.Before(b)` 完全等价。
const Format = "2006-01-02T15:04:05Z"

// BusinessZone 是「自然日」的业务时区（东八区）。
//
// 运营看到的「今天」「本月」「昨日营收」都按这个时区切分。
// 充电站遍布全国，运营总部在上海，用 UTC 切日会让凌晨的订单算到前一天。
const BusinessZone = "Asia/Shanghai"

// Location 返回业务时区（带缓存，失败时退化为固定 +08:00）。
func Location() *time.Location {
	loc, err := time.LoadLocation(BusinessZone)
	if err != nil {
		// 容器里可能没有 tzdata；固定 +08:00 与 Asia/Shanghai 当下的偏移一致。
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}

// Now 返回当前时刻（UTC）。
func Now() time.Time { return time.Now().UTC() }

// NowString 返回当前时刻的落库字符串。
func NowString() string { return Format2(Now()) }

// Format2 把时间格式化成落库字符串（UTC、秒精度）。
func Format2(t time.Time) string { return t.UTC().Format(Format) }

// Parse 解析落库字符串。兼容带偏移的历史格式（RFC3339）。
//
// 历史数据（迁移前）是带偏移的 RFC3339，新数据是固定的 Z 格式。
// 这里用 RFC3339 解析 —— 它同时接受 `2026-12-09T03:37:08Z`（Z 是 UTC 的
// 合法偏移写法）和 `2026-12-09T11:37:08+08:00`。
func Parse(s string) (time.Time, error) {
	return time.Parse(time.RFC3339, s)
}

// BusinessDayStart 返回「业务时区今天 0 点」对应的 UTC 落库字符串。
//
// 用途：所有「今日/本月」统计的起点。
// 例：CST 的 2026-12-09 00:00 = UTC 的 2026-12-08 16:00。
func BusinessDayStart(t time.Time) time.Time {
	loc := Location()
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc).UTC()
}

// BusinessMonthStart 返回「业务时区本月 1 号 0 点」对应的 UTC 落库字符串。
func BusinessMonthStart(t time.Time) time.Time {
	loc := Location()
	local := t.In(loc)
	return time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc).UTC()
}

// BusinessDayEnd 返回「业务时区今天 24 点」对应的 UTC 落库字符串。
func BusinessDayEnd(t time.Time) time.Time {
	return BusinessDayStart(t).AddDate(0, 0, 1)
}

// ParseBusinessDate 解析 YYYY-MM-DD（业务时区）并返回该日 0 点的 UTC 串。
func ParseBusinessDate(s string) (string, error) {
	loc := Location()
	t, err := time.ParseInLocation("2006-01-02", s, loc)
	if err != nil {
		return "", err
	}
	return Format2(t), nil
}

// BusinessDateEnd 解析 YYYY-MM-DD（业务时区）并返回「该日次日 0 点」的 UTC 串。
//
// 结束日含当天，所以边界取次日零点。
func BusinessDateEnd(s string) (string, error) {
	loc := Location()
	t, err := time.ParseInLocation("2006-01-02", s, loc)
	if err != nil {
		return "", err
	}
	return Format2(t.AddDate(0, 0, 1)), nil
}
