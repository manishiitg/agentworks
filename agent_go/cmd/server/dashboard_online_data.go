package server

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/manishiitg/coding-agent-loop/agent_go/pkg/workspace"
)

var appCreatePrefix = regexp.MustCompile(`(?i)^CREATE TABLE\s+`)
var appSQLName = regexp.MustCompile("^[A-Za-z_][A-Za-z_0-9]*$")

type appSeed struct {
	Name    string
	Schema  string
	Columns []string
	Rows    string
}

// Select all rows and DDL in one read transaction. JSON travels as text so
// SQLite integers do not pass through a float64, even for a 64-bit identifier.
func appTableSnapshot(ctx context.Context, c *workspace.Client, db string, available, chosen []string) ([]appSeed, error) {
	var queries []string
	var tables []appSeed
	if len(chosen) > 50 {
		return nil, fmt.Errorf("Choose up to 50 tables per release")
	}
	for _, name := range chosen {
		if !appSQLName.MatchString(name) || !appSelected(available, name) {
			return nil, fmt.Errorf("Review the selected database tables")
		}
		meta, e := c.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: db, SQL: fmt.Sprintf(`SELECT * FROM "%s" LIMIT 0`, name)})
		if e != nil || len(meta.Columns) == 0 {
			return nil, fmt.Errorf("Could not read the selected table columns")
		}
		var values []string
		for _, col := range meta.Columns {
			if !appSQLName.MatchString(col) {
				return nil, fmt.Errorf("Move tables with special column names separately")
			}
			values = append(values, `"`+col+`"`)
		}
		queries = append(queries, fmt.Sprintf(`SELECT '%[1]s' AS tbl, sql AS ddl, (SELECT json_group_array(json_array(%[2]s)) FROM "%[1]s") AS data FROM sqlite_master WHERE type='table' AND name='%[1]s'`, name, strings.Join(values, ",")))
		tables = append(tables, appSeed{Name: name, Columns: meta.Columns})
	}
	result, e := c.QueryAuthorizedWorkflowDB(ctx, workspace.QueryWorkflowDBParams{DBPath: db, SQL: strings.Join(queries, " UNION ALL "), MaxRows: len(chosen)})
	if e != nil || result.Truncated || len(result.Rows) != len(chosen) {
		return nil, fmt.Errorf("Could not snapshot every table. Check for binary columns or schema changes")
	}
	for i, row := range result.Rows {
		if row["tbl"] != tables[i].Name {
			return nil, fmt.Errorf("Database changed during publication")
		}
		tables[i].Schema, _ = row["ddl"].(string)
		tables[i].Rows, _ = row["data"].(string)
	}
	return tables, nil
}

func appSeedStatements(tables []appSeed) ([]workspace.WorkflowDBMutationStatement, error) {
	var ddl, rows []workspace.WorkflowDBMutationStatement
	for _, t := range tables {
		if !appSQLName.MatchString(t.Name) || strings.HasPrefix(strings.ToLower(t.Name), "sqlite_") || len(t.Columns) == 0 || strings.Contains(t.Schema, ";") || !regexp.MustCompile(`(?is)^CREATE TABLE\s+(?:"`+t.Name+`"|`+t.Name+`)\s*\(.*\)\s*(?:STRICT|WITHOUT ROWID)?\s*$`).MatchString(t.Schema) {
			return nil, fmt.Errorf("Use simple named tables for the initial data transfer")
		}
		var cols, expr []string
		for i, col := range t.Columns {
			if !appSQLName.MatchString(col) {
				return nil, fmt.Errorf("Unsupported column name")
			}
			cols = append(cols, `"`+col+`"`)
			expr = append(expr, fmt.Sprintf("json_extract(value,'$[%d]')", i))
		}
		var data [][]json.RawMessage
		if json.Unmarshal([]byte(t.Rows), &data) != nil || data == nil {
			return nil, fmt.Errorf("Incomplete table snapshot")
		}
		for _, row := range data {
			if len(row) != len(cols) {
				return nil, fmt.Errorf("Source row does not match schema")
			}
		}
		ddl = append(ddl, workspace.WorkflowDBMutationStatement{SQL: appCreatePrefix.ReplaceAllString(t.Schema, "CREATE TABLE IF NOT EXISTS "), RequireNewTable: t.Name})
		rows = append(rows, workspace.WorkflowDBMutationStatement{SQL: fmt.Sprintf(`INSERT INTO "%s" (%s) SELECT %s FROM json_each(?)`, t.Name, strings.Join(cols, ","), strings.Join(expr, ",")), Params: []any{t.Rows}})
	}
	return append(ddl, rows...), nil
}
