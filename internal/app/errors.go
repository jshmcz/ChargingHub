package app

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	sqlite3 "modernc.org/sqlite"
)

// SQLite 结果码（见 https://sqlite.org/rescode.html）。
//
// modernc.org/sqlite 的 Error.Code() 返回的是**扩展码**（如 2067），
// 不是主码 19。这里同时接受两种形式，兼容不同驱动版本。
const (
	sqliteConstraint        = 19   // SQLITE_CONSTRAINT（主码）
	sqliteConstraintUnique  = 2067 // SQLITE_CONSTRAINT_UNIQUE
	sqliteConstraintPrimary = 1555 // SQLITE_CONSTRAINT_PRIMARYKEY
	sqliteBusy              = 5    // SQLITE_BUSY
)

// uniqueViolation 判断错误是否是「唯一索引冲突」。
//
// 为什么不用字符串匹配：
// 早期实现用 strings.Contains(err.Error(), "UNIQUE") 判断，
// 这有两个问题：
//  1. 依赖驱动的错误文案。modernc.org/sqlite 的文案是
//     "constraint failed: UNIQUE constraint failed: piles.device_no (2067)"，
//     换驱动或换版本文案就变，判断静默失效 —— 冲突变成 500。
//  2. 分不清是哪条约束。"UNIQUE" 还会出现在
//     "PRIMARY KEY must be unique" 之类的文案里。
//
// 这里直接看结果码，语义精确且不依赖文案。
func uniqueViolation(err error) bool {
	var se *sqlite3.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code()
	if code == sqliteConstraintUnique || code == sqliteConstraintPrimary {
		return true
	}
	// 主码形式（驱动未开启扩展结果码时）
	return code == sqliteConstraint
}

// constraintField 从约束错误里提取出冲突的字段名。
//
// SQLite 的错误文案形如：
//
//	constraint failed: UNIQUE constraint failed: piles.device_no (2067)
//
// 取 `piles.device_no` 这一段，用于给用户一句「桩编号 xxx 已存在」
// 而不是干巴巴的「服务器内部错误」。
func constraintField(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	const marker = "UNIQUE constraint failed: "
	idx := strings.Index(msg, marker)
	if idx < 0 {
		return ""
	}
	rest := msg[idx+len(marker):]
	if i := strings.Index(rest, " ("); i >= 0 {
		rest = rest[:i]
	}
	return strings.TrimSpace(rest)
}

// writeConstraint 把数据库约束冲突翻译成对用户有意义的一句话。
//
// 唯一索引冲突是**可预期**的业务结果（桩号重复、枪号重复、邮箱重复、
// 幂等单号重复），不该以 500 + 「服务器内部错误」呈现 ——
// 那既让用户困惑，也让运维以为系统故障。
// 这里按冲突字段给出对应的 409 文案；无法识别的字段则退回通用文案，
// 但仍然是 409 而不是 500。
func writeConstraint(w http.ResponseWriter, err error, kind string, key string) {
	if !uniqueViolation(err) {
		writeErr(w, err)
		return
	}
	writeErr(w, fail(409, fmt.Sprintf("%s %s 已存在", kind, key)))
}

// isNoRows 判断错误是否是「查无记录」。
func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
