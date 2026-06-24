// Package migrate provides Turso-compatible schema creation helpers for ent.
package migrate

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"entgo.io/ent/schema/field"
)

// Schema manages schema creation for generated ent table metadata.
type Schema struct {
	drv    dialect.Driver
	tables []*schema.Table
}

// NewSchema creates a schema manager from an ent driver and the generated
// ent/migrate.Tables variable.
func NewSchema(drv dialect.Driver, tables []*schema.Table) *Schema {
	return &Schema{drv: drv, tables: tables}
}

// Create creates missing tables and indexes from generated ent metadata.
//
// Turso's current SQLite-compatible Go driver does not support every PRAGMA
// used by Atlas' SQLite inspector, so this helper intentionally avoids Atlas
// inspection and performs create-only initialization.
func (s *Schema) Create(ctx context.Context) error {
	return Create(ctx, s.drv, s.tables)
}

// Create creates missing tables and indexes from generated ent metadata.
func Create(ctx context.Context, drv dialect.Driver, tables []*schema.Table) error {
	tables, err := schema.CopyTables(tables)
	if err != nil {
		return fmt.Errorf("enturso/migrate: copy tables: %w", err)
	}
	ordered, err := orderTables(tables)
	if err != nil {
		return err
	}
	tx, err := drv.Tx(ctx)
	if err != nil {
		return fmt.Errorf("enturso/migrate: begin schema create: %w", err)
	}
	for _, t := range ordered {
		if t.View || t.Annotation != nil && t.Annotation.Skip {
			continue
		}
		exists, err := tableExists(ctx, tx, t.Name)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if exists {
			continue
		}
		if err := tx.Exec(ctx, createTableSQL(t), []any{}, nil); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("enturso/migrate: create table %q: %w", t.Name, err)
		}
		for _, idx := range t.Indexes {
			if len(idx.Columns) == 0 {
				continue
			}
			if err := tx.Exec(ctx, createIndexSQL(t.Name, idx), []any{}, nil); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("enturso/migrate: create index %q: %w", idx.Name, err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("enturso/migrate: commit schema create: %w", err)
	}
	return nil
}

func tableExists(ctx context.Context, conn dialect.ExecQuerier, name string) (bool, error) {
	rows := &entsql.Rows{}
	err := conn.Query(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`, []any{"table", name}, rows)
	if err != nil {
		return false, fmt.Errorf("enturso/migrate: inspect table %q: %w", name, err)
	}
	defer rows.Close()
	if !rows.Next() {
		return false, rows.Err()
	}
	var n int
	if err := rows.Scan(&n); err != nil {
		return false, fmt.Errorf("enturso/migrate: scan table %q existence: %w", name, err)
	}
	return n > 0, rows.Err()
}

func createTableSQL(t *schema.Table) string {
	parts := make([]string, 0, len(t.Columns)+len(t.ForeignKeys)+2)
	for _, c := range t.Columns {
		parts = append(parts, columnSQL(t, c))
	}
	if len(t.PrimaryKey) > 0 && !singleIncrementPrimaryKey(t) {
		parts = append(parts, "PRIMARY KEY ("+joinColumnNames(t.PrimaryKey)+")")
	}
	for _, fk := range t.ForeignKeys {
		parts = append(parts, foreignKeySQL(fk))
	}
	addChecks(&parts, t)
	return "CREATE TABLE IF NOT EXISTS " + quoteIdent(t.Name) + " (" + strings.Join(parts, ", ") + ")"
}

func columnSQL(t *schema.Table, c *schema.Column) string {
	parts := []string{quoteIdent(c.Name), columnType(c)}
	if singleIncrementPrimaryColumn(t, c) {
		parts = append(parts, "PRIMARY KEY AUTOINCREMENT")
	} else {
		if c.Unique {
			parts = append(parts, "UNIQUE")
		}
		if c.Nullable {
			parts = append(parts, "NULL")
		} else {
			parts = append(parts, "NOT NULL")
		}
		writeDefault(&parts, c)
	}
	if c.Collation != "" {
		parts = append(parts, "COLLATE", quoteIdent(c.Collation))
	}
	if c.Attr != "" {
		parts = append(parts, c.Attr)
	}
	return strings.Join(parts, " ")
}

func columnType(c *schema.Column) string {
	if c.SchemaType != nil && c.SchemaType[dialect.SQLite] != "" {
		return c.SchemaType[dialect.SQLite]
	}
	switch c.Type {
	case field.TypeBool:
		return "bool"
	case field.TypeInt8, field.TypeUint8, field.TypeInt16, field.TypeUint16, field.TypeInt32,
		field.TypeUint32, field.TypeUint, field.TypeInt, field.TypeInt64, field.TypeUint64:
		return "integer"
	case field.TypeBytes:
		return "blob"
	case field.TypeString, field.TypeEnum:
		return "text"
	case field.TypeFloat32, field.TypeFloat64:
		return "real"
	case field.TypeTime:
		return "datetime"
	case field.TypeJSON:
		return "json"
	case field.TypeUUID:
		return "uuid"
	case field.TypeOther:
		if c.SchemaType != nil && c.SchemaType[dialect.SQLite] != "" {
			return c.SchemaType[dialect.SQLite]
		}
	}
	panic(fmt.Sprintf("enturso/migrate: unsupported column type %q for %q", c.Type.String(), c.Name))
}

func writeDefault(parts *[]string, c *schema.Column) {
	if c.Default == nil {
		return
	}
	value := fmt.Sprint(c.Default)
	switch v := c.Default.(type) {
	case schema.Expr:
		value = string(v)
	case bool:
		value = strconv.FormatBool(v)
	case string:
		if t := c.Type; t != field.TypeUUID && t != field.TypeTime && !t.Numeric() {
			value = quoteString(v)
		}
	}
	*parts = append(*parts, "DEFAULT", value)
}

func foreignKeySQL(fk *schema.ForeignKey) string {
	parts := make([]string, 0, 12)
	if fk.Symbol != "" {
		parts = append(parts, "CONSTRAINT", quoteIdent(fk.Symbol))
	}
	parts = append(parts,
		"FOREIGN KEY ("+joinColumnNames(fk.Columns)+")",
		"REFERENCES", quoteIdent(fk.RefTable.Name),
		"("+joinColumnNames(fk.RefColumns)+")",
	)
	if fk.OnDelete != "" {
		parts = append(parts, "ON DELETE", string(fk.OnDelete))
	}
	if fk.OnUpdate != "" {
		parts = append(parts, "ON UPDATE", string(fk.OnUpdate))
	}
	return strings.Join(parts, " ")
}

func createIndexSQL(table string, idx *schema.Index) string {
	parts := []string{"CREATE"}
	if idx.Unique {
		parts = append(parts, "UNIQUE")
	}
	parts = append(parts, "INDEX IF NOT EXISTS", quoteIdent(idx.Name), "ON", quoteIdent(table), "("+indexColumnsSQL(idx)+")")
	if idx.Annotation != nil && idx.Annotation.Where != "" {
		parts = append(parts, "WHERE", idx.Annotation.Where)
	}
	return strings.Join(parts, " ")
}

func indexColumnsSQL(idx *schema.Index) string {
	columns := make([]string, len(idx.Columns))
	for i, c := range idx.Columns {
		part := quoteIdent(c.Name)
		if idx.Annotation != nil && (idx.Annotation.Desc || idx.Annotation.DescColumns[c.Name]) {
			part += " DESC"
		}
		columns[i] = part
	}
	return strings.Join(columns, ", ")
}

func addChecks(parts *[]string, t *schema.Table) {
	if t.Annotation == nil {
		return
	}
	if check := strings.TrimSpace(t.Annotation.Check); check != "" {
		*parts = append(*parts, "CHECK "+checkExpr(check))
	}
	names := make([]string, 0, len(t.Annotation.Checks))
	for name := range t.Annotation.Checks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		check := strings.TrimSpace(t.Annotation.Checks[name])
		if check == "" {
			continue
		}
		*parts = append(*parts, "CONSTRAINT "+quoteIdent(name)+" CHECK "+checkExpr(check))
	}
}

func checkExpr(expr string) string {
	if !strings.HasPrefix(expr, "(") || !strings.HasSuffix(expr, ")") {
		return "(" + expr + ")"
	}
	return expr
}

func singleIncrementPrimaryKey(t *schema.Table) bool {
	return len(t.PrimaryKey) == 1 && t.PrimaryKey[0].Increment && integerColumn(t.PrimaryKey[0])
}

func singleIncrementPrimaryColumn(t *schema.Table, c *schema.Column) bool {
	return singleIncrementPrimaryKey(t) && t.PrimaryKey[0].Name == c.Name
}

func integerColumn(c *schema.Column) bool {
	return c.Type >= field.TypeInt8 && c.Type <= field.TypeUint64
}

func joinColumnNames(columns []*schema.Column) string {
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = quoteIdent(c.Name)
	}
	return strings.Join(names, ", ")
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func quoteString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func orderTables(tables []*schema.Table) ([]*schema.Table, error) {
	byName := make(map[string]*schema.Table, len(tables))
	for _, t := range tables {
		byName[t.Name] = t
	}
	visiting := make(map[string]bool)
	visited := make(map[string]bool)
	ordered := make([]*schema.Table, 0, len(tables))
	var visit func(*schema.Table) error
	visit = func(t *schema.Table) error {
		if visited[t.Name] {
			return nil
		}
		if visiting[t.Name] {
			return fmt.Errorf("enturso/migrate: circular foreign keys involving table %q cannot be created inline", t.Name)
		}
		visiting[t.Name] = true
		for _, fk := range t.ForeignKeys {
			if fk.RefTable == nil || fk.RefTable.Name == t.Name {
				continue
			}
			if ref := byName[fk.RefTable.Name]; ref != nil {
				if err := visit(ref); err != nil {
					return err
				}
			}
		}
		visiting[t.Name] = false
		visited[t.Name] = true
		ordered = append(ordered, t)
		return nil
	}
	for _, t := range tables {
		if err := visit(t); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}
