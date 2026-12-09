package app

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/config"
)

// legacySchemaNoFK 生成「外键机制空转」形态的历史库结构。
//
// 历史库真实的形态就是这样：DSN 里带着 _pragma=foreign_keys(ON)，
// 但建表语句里 0 处 REFERENCES —— 约束从未生效。
func legacySchemaNoFK() string {
	re := regexp.MustCompile(` REFERENCES \w+\(\w+\)`)
	return re.ReplaceAllString(schema, "")
}

// openLegacyDB 用「无外键」结构建库，再写入一份完整的父子数据。
func openLegacyDB(t *testing.T, withOrphan bool) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(legacySchemaNoFK()); err != nil {
		t.Fatal(err)
	}
	stmt := func(q string, args ...any) {
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}
	stmt(`INSERT INTO tenants(id,name,status,created_at) VALUES(1,'T1','active','2026-01-01T00:00:00Z')`)
	stmt(`INSERT INTO users(id,phone,name,password_hash,role,status,created_at)
		VALUES(1,'13800000001','U','x','user','active','2026-01-01T00:00:00Z')`)
	stmt(`INSERT INTO tenant_users(id,tenant_id,user_id,role,status,created_at)
		VALUES(1,1,1,'tenant_admin','active','2026-01-01T00:00:00Z')`)
	stmt(`INSERT INTO stations(id,tenant_id,name,status,created_at) VALUES(1,1,'S1','active','2026-01-01T00:00:00Z')`)
	stmt(`INSERT INTO piles(id,tenant_id,station_id,device_no,status,enabled,created_at)
		VALUES(1,1,1,'32068400000001','online',1,'2026-01-01T00:00:00Z')`)
	if withOrphan {
		// 枪挂在不存在的桩上：孤儿数据。
		stmt(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,status,created_at)
			VALUES(1,1,999,1,'idle','2026-01-01T00:00:00Z')`)
	} else {
		stmt(`INSERT INTO guns(id,tenant_id,pile_id,gun_no,status,created_at)
			VALUES(1,1,1,1,'idle','2026-01-01T00:00:00Z')`)
	}
	stmt(`INSERT INTO orders(id,tenant_id,station_id,gun_id,tenant_user_id,status,start_at,created_at)
		VALUES(1,1,1,1,1,'charging','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)
	db.Close()
	return path
}

// TestForeignKeysAppliedOnLegacyDB 验证：历史库升级后外键约束真的生效。
func TestForeignKeysAppliedOnLegacyDB(t *testing.T) {
	path := openLegacyDB(t, false)
	db, err := OpenDB(config.Config{DBPath: path, SecretKey: "test-secret-key-for-fk-only"})
	if err != nil {
		t.Fatalf("OpenDB on legacy db failed: %v", err)
	}
	defer db.Close()

	// 约束必须真的建出来了。
	for _, c := range []struct{ table, col, parent string }{
		{"guns", "pile_id", "piles"},
		{"piles", "station_id", "stations"},
		{"orders", "gun_id", "guns"},
		{"tenant_users", "user_id", "users"},
		{"wallet_ledgers", "wallet_id", "wallets"},
	} {
		has, err := tableHasFKs(db, c.table, []fkSpec{{col: c.col, parent: c.parent, pcol: "id"}})
		if err != nil {
			t.Fatal(err)
		}
		if !has {
			t.Fatalf("%s.%s → %s 的外键约束没有建出来", c.table, c.col, c.parent)
		}
	}

	// 数据必须完好。
	var gunPile int64
	if err = db.QueryRow(`SELECT pile_id FROM guns WHERE id=1`).Scan(&gunPile); err != nil {
		t.Fatal(err)
	}
	if gunPile != 1 {
		t.Fatalf("guns 数据丢失: pile_id=%d", gunPile)
	}

	// 索引与触发器必须还在（重建表会连带删掉它们）。
	for _, idx := range []string{"idx_guns_pile", "idx_guns_tenant", "idx_guns_status", "idx_piles_dev14"} {
		var n int
		if err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("索引 %s 在重建后丢失", idx)
		}
	}
	var trg int
	if err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='trigger' AND name='trg_piles_dev14_ins'`).Scan(&trg); err != nil {
		t.Fatal(err)
	}
	if trg != 1 {
		t.Fatal("触发器 trg_piles_dev14_ins 在重建后丢失")
	}

	// 外键必须真的会拦：枪挂到不存在的桩上应当被拒绝。
	if _, err = db.Exec(`INSERT INTO guns(tenant_id,pile_id,gun_no,status,created_at)
		VALUES(1,9999,7,'idle','2026-01-01T00:00:00Z')`); err == nil {
		t.Fatal("外键未生效：枪挂到了不存在的桩上")
	}

	// 不得存在孤儿行。
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	bad := 0
	for rows.Next() {
		var tbl, parent sql.NullString
		var rowid, fkid sql.NullInt64
		if err = rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
			t.Fatal(err)
		}
		bad++
	}
	if bad != 0 {
		t.Fatalf("外键自检发现 %d 条孤儿数据", bad)
	}
}

// TestForeignKeysSkipWhenOrphans 验证：库里有孤儿数据时跳过约束，而不是把系统搞坏。
func TestForeignKeysSkipWhenOrphans(t *testing.T) {
	path := openLegacyDB(t, true)
	db, err := OpenDB(config.Config{DBPath: path, SecretKey: "test-secret-key-for-fk-only"})
	if err != nil {
		t.Fatalf("OpenDB on legacy db with orphans failed: %v", err)
	}
	defer db.Close()

	// guns 有孤儿行 → 不应被加上外键约束。
	has, err := tableHasFKs(db, "guns", []fkSpec{{col: "pile_id", parent: "piles", pcol: "id"}})
	if err != nil {
		t.Fatal(err)
	}
	if has {
		t.Fatal("存在孤儿数据时不应加外键约束（否则后续 UPDATE 会直接失败）")
	}
	// 没有孤儿的表照常加约束。
	has, err = tableHasFKs(db, "orders", []fkSpec{{col: "gun_id", parent: "guns", pcol: "id"}})
	if err != nil {
		t.Fatal(err)
	}
	if !has {
		t.Fatal("无孤儿的表应当照常补上外键约束")
	}
	// 孤儿行本身必须还在，不能被迁移删掉。
	var n int
	if err = db.QueryRow(`SELECT COUNT(*) FROM guns WHERE id=1`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatal("孤儿行在迁移中被删除了")
	}
}

// TestForeignKeysIdempotent 验证迁移可重复执行。
func TestForeignKeysIdempotent(t *testing.T) {
	path := openLegacyDB(t, false)
	db, err := OpenDB(config.Config{DBPath: path, SecretKey: "test-secret-key-for-fk-only"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	for i := 0; i < 3; i++ {
		if err = migrateForeignKeys(db); err != nil {
			t.Fatalf("第 %d 次执行失败: %v", i, err)
		}
	}
	// 重复执行后数据不能变。
	var gunCount, orderCount int
	if err = db.QueryRow(`SELECT COUNT(*) FROM guns`).Scan(&gunCount); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT COUNT(*) FROM orders`).Scan(&orderCount); err != nil {
		t.Fatal(err)
	}
	if gunCount != 1 || orderCount != 1 {
		t.Fatalf("重复执行后数据变了: guns=%d orders=%d", gunCount, orderCount)
	}
}

// TestSchemaTableDDLExtraction 验证能从 schema 常量里正确切出每张表的建表语句。
func TestSchemaTableDDLExtraction(t *testing.T) {
	for _, name := range fkTableNames() {
		ddl, ok := schemaTableDDL(name)
		if !ok {
			t.Fatalf("无法从 schema 中提取表 %s", name)
		}
		if !regexp.MustCompile(`(?s)^CREATE TABLE IF NOT EXISTS ` + name + ` \(.*\)$`).MatchString(ddl) {
			t.Fatalf("表 %s 的建表语句提取有误: %.80s", name, ddl)
		}
	}
	// 括号配对必须正确：users 表里有多行中文注释，
	// 其中还出现过 `substr(device_no,-14)=?` 这种带括号的文本。
	ddl, ok := schemaTableDDL("users")
	if !ok {
		t.Fatal("无法提取 users")
	}
	if !regexp.MustCompile(`self_registered INTEGER NOT NULL DEFAULT 0`).MatchString(ddl) {
		t.Fatal("users 建表语句被截断了")
	}
}

// TestForeignKeySpecsCoverSchema 验证：spec 里列的每一列在 schema 里都真实存在。
func TestForeignKeySpecsCoverSchema(t *testing.T) {
	for table, specs := range foreignKeySpecs {
		ddl, ok := schemaTableDDL(table)
		if !ok {
			t.Fatalf("schema 中没有表 %s", table)
		}
		for _, s := range specs {
			if !regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(s.col) + `\s`).MatchString(ddl) {
				t.Fatalf("表 %s 没有列 %s", table, s.col)
			}
			if _, ok := schemaTableDDL(s.parent); !ok {
				t.Fatalf("父表 %s 不存在", s.parent)
			}
		}
	}
	fmt.Printf("外键约束共 %d 条，覆盖 %d 张表\n", func() int {
		n := 0
		for _, s := range foreignKeySpecs {
			n += len(s)
		}
		return n
	}(), len(foreignKeySpecs))
}
