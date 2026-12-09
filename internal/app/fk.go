package app

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
)

// 外键约束迁移。
//
// 背景：DSN 里从第一天起就带着 `_pragma=foreign_keys(ON)`，
// 但 schema 里 0 处 REFERENCES —— SQLite 的外键机制要求「表定义里显式写 REFERENCES」，
// 光开 pragma 没有任何约束力。结果是：
//   - 枪可以挂在不存在的桩上（guns.pile_id = 999）；
//   - 订单可以挂在不存在的租户/枪/租户用户上；
//   - 钱包流水可以指向不存在的钱包。
// 这些脏数据不会报错，只会静默地让对账与统计失真。
//
// 做法：SQLite 的 ALTER TABLE 不支持「加约束」，唯一途径是重建表。
// 重建要处理三件容易被忽略的事：
//  1. PRAGMA foreign_keys 是**连接级**设置，且**在事务内切换无效** → 必须在事务外关掉；
//  2. ALTER TABLE ... RENAME 在 legacy_alter_table=OFF（默认）时会把其它表里
//     指向本表的外键定义一并改写 → 重建期间必须显式设为 ON；
//  3. DROP TABLE 会连带删掉该表的**命名索引与触发器**（自动索引由表定义重建，
//     但 idx_piles_dev14、trg_piles_dev14_* 这类必须显式恢复）。
//
// 安全策略：发现孤儿数据就**跳过**该表的外键重建，只记日志。
// 理由是 SQLite 在 UPDATE 一行时同样会校验外键 ——
// 库里已存在孤儿行时给它们改状态会直接报 FOREIGN KEY constraint failed，
// 那等于「打开约束反而把系统搞坏」。跳过 + 告警 + 下次启动自动补，
// 是唯一不会中断现场业务的做法。

// fkSpec 描述一条外键约束：
// 子表 table 的 col 列，必须能在父表 parent 的 pcol 列上找到对应值。
type fkSpec struct {
	col    string
	parent string
	pcol   string
}

// foreignKeySpecs 全库的外键约束清单：表名 → 该表需要的外键列表。
//
// 覆盖范围有意保守：只约束「父行一定存在、且业务上不会被删除」的父子关系。
// 明确**不**加外键的列：
//   - notifications.gun_id / audit_logs.tenant_id / alerts.tenant_id /
//     messages.tenant_id：默认值 0 表示「不指向具体某行」，不是真的外键；
//   - orders.reservation_id：0 表示「非预约发起」；
//   - wallet_ledgers.operator_id：0 表示「系统操作」；
//   - sessions.tenant_id / tenant_user_id：平台超管登录时为 0。
// 给这些列加外键会让平台级账号无法写入。
var foreignKeySpecs = map[string][]fkSpec{
	"tenant_users": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "user_id", parent: "users", pcol: "id"},
	},
	"wallets": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "tenant_user_id", parent: "tenant_users", pcol: "id"},
	},
	"wallet_ledgers": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "wallet_id", parent: "wallets", pcol: "id"},
		{col: "tenant_user_id", parent: "tenant_users", pcol: "id"},
	},
	"stations": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
	},
	"station_tariffs": {
		{col: "station_id", parent: "stations", pcol: "id"},
	},
	"piles": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "station_id", parent: "stations", pcol: "id"},
	},
	"guns": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "pile_id", parent: "piles", pcol: "id"},
	},
	"reservations": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "station_id", parent: "stations", pcol: "id"},
		{col: "gun_id", parent: "guns", pcol: "id"},
		{col: "tenant_user_id", parent: "tenant_users", pcol: "id"},
	},
	"orders": {
		{col: "tenant_id", parent: "tenants", pcol: "id"},
		{col: "station_id", parent: "stations", pcol: "id"},
		{col: "gun_id", parent: "guns", pcol: "id"},
		{col: "tenant_user_id", parent: "tenant_users", pcol: "id"},
	},
	"energy_snapshots": {
		{col: "order_id", parent: "orders", pcol: "id"},
	},
	"order_anomalies": {
		{col: "order_id", parent: "orders", pcol: "id"},
	},
	"messages": {
		{col: "user_id", parent: "users", pcol: "id"},
	},
}

// fkTableNames 返回需要外键约束的表名（按字典序，保证迁移顺序稳定可复现）。
func fkTableNames() []string {
	names := make([]string, 0, len(foreignKeySpecs))
	for name := range foreignKeySpecs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// migrateForeignKeys 为已有库补上外键约束。
//
// 幂等：已经带约束的表直接跳过。可以在每次启动时安全调用。
func migrateForeignKeys(db *sql.DB) error {
	// 重建期间必须关掉外键强制。
	// PRAGMA foreign_keys 是连接级设置，且在事务内切换无效 —— 必须放在事务外。
	if _, err := db.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		return fmt.Errorf("关闭外键强制失败: %w", err)
	}
	// legacy_alter_table=ON：ALTER TABLE ... RENAME 只改表名，
	// 不改写其它表里指向它的外键定义（那些定义正是我们要保留的）。
	if _, err := db.Exec(`PRAGMA legacy_alter_table=ON`); err != nil {
		return fmt.Errorf("设置 legacy_alter_table 失败: %w", err)
	}
	defer func() {
		_, _ = db.Exec(`PRAGMA legacy_alter_table=OFF`)
		_, _ = db.Exec(`PRAGMA foreign_keys=ON`)
	}()

	for _, name := range fkTableNames() {
		specs := foreignKeySpecs[name]
		has, err := tableHasFKs(db, name, specs)
		if err != nil {
			return err
		}
		if has {
			continue
		}
		orphans, err := fkOrphanReport(db, name, specs)
		if err != nil {
			return err
		}
		if len(orphans) > 0 {
			appLog.Printf("migrate: 表 %s 存在孤儿数据（%s），本次跳过外键约束；清理后重启会自动补上",
				name, strings.Join(orphans, "，"))
			continue
		}
		if err = rebuildTableWithFKs(db, name); err != nil {
			// 单表失败不影响其它表：继续把能加的加上，加不上的记日志。
			appLog.Printf("migrate: 表 %s 外键重建失败，本次跳过：%v", name, err)
			continue
		}
		appLog.Printf("migrate: 表 %s 已补上外键约束", name)
	}
	reportForeignKeyViolations(db)
	return nil
}

// reportForeignKeyViolations 打印仍存在的孤儿行。
//
// 只告警不阻断启动：孤儿数据是历史脏数据，需要运维清理，
// 但绝不能因此让整个服务起不来。
func reportForeignKeyViolations(db *sql.DB) {
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if count <= 20 {
			// PRAGMA foreign_key_check 返回 4 列：table / rowid / parent / fkid
			var tbl, parent sql.NullString
			var rowid, fkid sql.NullInt64
			if err = rows.Scan(&tbl, &rowid, &parent, &fkid); err != nil {
				continue
			}
			appLog.Printf("migrate: 孤儿数据 表=%v 行=%v 指向 %v", tbl.String, rowid.Int64, parent.String)
		}
	}
	if count > 0 {
		appLog.Printf("migrate: 外键自检发现 %d 条孤儿数据（仅告警，不阻断启动）", count)
	}
}

// tableHasFKs 判断表上是否已经具备全部期望的外键约束。
func tableHasFKs(db *sql.DB, table string, specs []fkSpec) (bool, error) {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA foreign_key_list(%s)`, table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		// PRAGMA foreign_key_list 返回 8 列：
		// id / seq / table / from / to / on_update / on_delete / match
		var id, seq int
		var parent, from, to, onUpdate, onDelete, match sql.NullString
		if err = rows.Scan(&id, &seq, &parent, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			return false, err
		}
		pcol := "id"
		if to.Valid && to.String != "" {
			pcol = to.String
		}
		got[fmt.Sprintf("%s|%s|%s", from.String, parent.String, pcol)] = true
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	for _, s := range specs {
		if !got[fmt.Sprintf("%s|%s|%s", s.col, s.parent, s.pcol)] {
			return false, nil
		}
	}
	return true, nil
}

// fkOrphanReport 统计该表上每条外键的孤儿行数量，返回可读的说明列表。
func fkOrphanReport(db *sql.DB, table string, specs []fkSpec) ([]string, error) {
	var out []string
	for _, s := range specs {
		exists, err := tableExists(db, s.parent)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		q := fmt.Sprintf(`SELECT COUNT(*) FROM %s c LEFT JOIN %s p ON c.%s=p.%s WHERE p.%s IS NULL`,
			table, s.parent, s.col, s.pcol, s.pcol)
		var n int64
		if err = db.QueryRow(q).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			out = append(out, fmt.Sprintf("%s.%s → %s.%s 有 %d 条", table, s.col, s.parent, s.pcol, n))
		}
	}
	return out, nil
}

// tableExists 判断表是否存在。
func tableExists(db *sql.DB, name string) (bool, error) {
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// rebuildTableWithFKs 用 schema 里的标准表定义重建某张表，从而带上外键约束。
//
// 数据搬运策略：
//   - 新表按 schema 的标准定义建（列顺序、标准默认值、唯一约束都在）；
//   - 只搬运「旧表与新表都存在」的列，并按新表的列序显式列出；
//   - 旧表若存在 schema 里没有的列（说明有列被漏删），**放弃重建**并报错，
//     宁可少一条约束也不能在迁移中丢数据。
func rebuildTableWithFKs(db *sql.DB, table string) error {
	ddl, ok := schemaTableDDL(table)
	if !ok {
		return fmt.Errorf("schema 中没有表 %s 的建表语句", table)
	}
	newDDL := strings.Replace(ddl, "CREATE TABLE IF NOT EXISTS "+table+" (", "CREATE TABLE "+table+"_fknew (", 1)
	if newDDL == ddl {
		return fmt.Errorf("无法把表 %s 改写为临时表", table)
	}
	// DROP TABLE 会连带删除命名索引与触发器，先存下来。
	objs, err := saveTableObjects(db, table)
	if err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err = tx.Exec(newDDL); err != nil {
		return fmt.Errorf("建临时表失败: %w", err)
	}
	newCols, err := tableColumns(tx, table+"_fknew")
	if err != nil {
		return err
	}
	oldCols, err := tableColumns(tx, table)
	if err != nil {
		return err
	}
	if missing := missingCols(oldCols, newCols); len(missing) > 0 {
		return fmt.Errorf("旧表存在 schema 中没有的列 %v，放弃重建", missing)
	}
	quoted := make([]string, 0, len(newCols))
	for _, c := range newCols {
		quoted = append(quoted, `"`+c+`"`)
	}
	colList := strings.Join(quoted, ",")
	if _, err = tx.Exec(fmt.Sprintf(`INSERT INTO %s_fknew (%s) SELECT %s FROM %s`,
		table, colList, colList, table)); err != nil {
		return fmt.Errorf("拷贝数据失败: %w", err)
	}
	if _, err = tx.Exec(fmt.Sprintf(`DROP TABLE %s`, table)); err != nil {
		return err
	}
	if _, err = tx.Exec(fmt.Sprintf(`ALTER TABLE %s_fknew RENAME TO %s`, table, table)); err != nil {
		return err
	}
	// 恢复命名索引与触发器（自动索引由新表定义里的 UNIQUE 约束自动重建）。
	for _, o := range objs {
		if _, err = tx.Exec(o); err != nil {
			return fmt.Errorf("恢复索引/触发器失败: %w", err)
		}
	}
	return tx.Commit()
}

// saveTableObjects 取出该表的命名索引与触发器定义。
//
// 自动索引（表级 UNIQUE 约束生成的 sqlite_autoindex_*）的 sqlite_master.sql 为 NULL，
// 会被自然过滤掉 —— 它们由新表定义里的 UNIQUE 约束自动重建。
func saveTableObjects(db *sql.DB, table string) ([]string, error) {
	rows, err := db.Query(`SELECT sql FROM sqlite_master
		WHERE tbl_name=? AND type IN ('index','trigger') AND sql IS NOT NULL`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s sql.NullString
		if err = rows.Scan(&s); err != nil {
			return nil, err
		}
		if s.Valid && strings.TrimSpace(s.String) != "" {
			out = append(out, s.String)
		}
	}
	return out, rows.Err()
}

// sqlQueryer 兼容 *sql.DB 与 *sql.Tx 的查询接口。
type sqlQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

// tableColumns 返回表的列名（按表定义顺序）。
func tableColumns(q sqlQueryer, table string) ([]string, error) {
	rows, err := q.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err = rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols = append(cols, name)
	}
	return cols, rows.Err()
}

// missingCols 返回 old 中有、new 中没有的列。
func missingCols(old, new []string) []string {
	has := map[string]bool{}
	for _, c := range new {
		has[c] = true
	}
	var out []string
	for _, c := range old {
		if !has[c] {
			out = append(out, c)
		}
	}
	return out
}

// schemaTableDDL 从 schema 常量里取出某张表的建表语句（含注释）。
func schemaTableDDL(table string) (string, bool) {
	marker := "CREATE TABLE IF NOT EXISTS " + table + " ("
	idx := strings.Index(schema, marker)
	if idx < 0 {
		return "", false
	}
	open := idx + len(marker) - 1
	end, ok := matchParen(schema, open)
	if !ok {
		return "", false
	}
	return schema[idx : end+1], true
}

// matchParen 返回与 src[open] 这个左括号配对的右括号下标。
//
// 扫描时跳过字符串字面量、行注释与块注释 ——
// schema 的注释里出现过 `substr(device_no,-14)=?` 这种带括号的文本，
// 不做注释处理就会把括号配对算错。
func matchParen(src string, open int) (int, bool) {
	depth := 0
	for i := open; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			if j < 0 {
				return 0, false
			}
			i += 2 + j + 1
		case c == '\'' || c == '"' || c == '`':
			quote := c
			i++
			for i < len(src) {
				if src[i] == quote {
					if i+1 < len(src) && src[i+1] == quote {
						i++
						continue
					}
					break
				}
				i++
			}
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}
