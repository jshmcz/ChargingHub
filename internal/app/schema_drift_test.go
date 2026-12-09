package app

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/config"
)

// 测试库用的是一套**手写 DDL**（newFundsTestDB），不是生产的 schema 常量。
// 原因很简单：生产 schema 里不少列是 NOT NULL 且无默认值
//（users.created_at 等），测试的插入语句不带这些列，
// 直接用生产 schema 会让几十条插入全部报 NOT NULL 约束失败。
//
// 代价是：两边会悄悄脱节。
// 生产加了 piles.maintenance_status，测试 DDL 没加 →
// getGun 的查询报 "no such column" → 一片测试以 404 失败，
// 而真正的根因藏在几百行之外，几乎无法靠读报错定位。
//
// 这个用例把两边的列集合做比对：生产加列后若忘了同步测试 DDL，这里立刻点名。

// TestTestDBSchemaKeepsUpWithProduction 守护测试库 DDL 与生产 schema 不脱节。
func TestTestDBSchemaKeepsUpWithProduction(t *testing.T) {
	// 生产侧：用真实的 OpenDB 走完全部迁移，得到「最终结构」。
	prodPath := filepath.Join(t.TempDir(), "prod.db")
	prod, err := OpenDB(config.Config{DBPath: prodPath, SecretKey: "test-secret-key-for-drift-only"})
	if err != nil {
		t.Fatal(err)
	}
	defer prod.Close()

	// 测试侧：newFundsTestDB 的手写 DDL。
	testDB := newFundsTestDB(t)
	defer testDB.Close()

	prodCols := allTableColumns(t, prod)
	testCols := allTableColumns(t, testDB)

	for table, pcols := range prodCols {
		tcols, ok := testCols[table]
		if !ok {
			// 测试库不需要这张表（例如 alerts / messages），不算脱节。
			continue
		}
		for _, c := range pcols {
			if !containsStr(tcols, c) {
				t.Errorf("测试库表 %s 缺少列 %s（生产 schema 已有）—— 请同步 newFundsTestDB 里的建表 DDL", table, c)
			}
		}
	}
}

// allTableColumns 读取库里所有表的列名集合。
func allTableColumns(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, tb := range tables {
		cols, err := tableColumns(db, tb)
		if err != nil {
			t.Fatal(err)
		}
		out[tb] = cols
	}
	return out
}

func containsStr(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}
