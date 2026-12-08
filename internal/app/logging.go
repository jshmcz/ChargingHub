package app

import (
	"log"
	"os"
)

// 审计日志：internal/app 此前没有任何日志，登录、充值、退款、结算等
// 资金与状态变更全部无留痕，出了差错无法追溯。这里统一补上。
//
// 日志格式保持行式、字段固定，便于 grep 与后续接入采集：
//   [app] 2026/12/08 17:00:00 op=settle order=12 amount=500 balance=1200

var appLog = log.New(os.Stdout, "[app] ", log.LstdFlags|log.Lmsgprefix)

// logf 输出应用层审计日志。
func (a *App) logf(format string, args ...any) {
	appLog.Printf(format, args...)
}
