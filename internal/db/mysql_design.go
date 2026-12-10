package db

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

func (mysqlEngine) CommonTypes() []string {
	return []string{"int", "bigint", "smallint", "tinyint(1)", "decimal(12,2)", "float", "double", "varchar(255)", "text",
		"date", "datetime", "timestamp", "time", "json", "blob"}
}

func (mysqlEngine) FirstColumn() ColumnDesign {
	return ColumnDesign{Name: "id", PrimaryKey: true, Type: "bigint", AutoIncrement: true}
}

func (mysqlEngine) ColumnTypeFor(duckType string) string { return columnTypesFor(duckType).mysql }

func (mysqlEngine) CanonicalType(typ string) string {
	t := strings.TrimSpace(typ)
	if strings.ToLower(t) == "tinyint(1)" {
		return "BOOLEAN"
	}
	return commonCanonical(t)
}

func (mysqlEngine) ModifyColumnSQL(d Dialect, _ TableDesign, was, now ColumnDesign) ([]string, error) {
	if err := columnChangeError(was, now); err != nil {
		return nil, err
	}
	name := d.Quote(now.Name)
	if now.Type == was.Type && now.Nullable == was.Nullable && now.Comment == was.Comment {
		if now.Default == "" {
			return []string{"ALTER COLUMN " + name + " DROP DEFAULT"}, nil
		}
		return []string{"ALTER COLUMN " + name + " SET DEFAULT " + now.Default}, nil
	}
	// MODIFY writes the whole column again, what MySQL keeps besides
	// included.
	return []string{"MODIFY COLUMN " + columnSQL(d, now, false)}, nil
}

func (mysqlEngine) RenameObjectSQL(obj Object, name string) (string, error) {
	return renameTableSQL(mysqlDialect{}, obj, name), nil
}

func (mysqlEngine) RenameColumnSQL(d Dialect, schema, table, column, name string) string {
	return renameColumnSQL(d, schema, table, column, name)
}

func (mysqlEngine) AddColumnSQL(d Dialect, schema, table, definition string) string {
	return addColumnSQL(d, schema, table, definition)
}

func (mysqlEngine) DropColumnSQL(d Dialect, schema, table string, c ColumnDesign) []string {
	return dropColumnSQL(d, schema, table, c)
}

func (mysqlEngine) ColumnCommentSQL(d Dialect, schema, table, column, _, comment string) string {
	return columnCommentSQL(d, schema, table, column, comment)
}

func (mysqlEngine) ScriptPreamble(bool) string { return "" }

func (mysqlEngine) TypeKindOf(typ string) (TypeKind, string, string) {
	return commonTypeKind(typ, true, false)
}

func (mysqlEngine) TypeOfKind(kind TypeKind, size, scale string) string {
	return typesOfKind(kind, size, scale).mysql
}

func (mysqlEngine) NullableWrapper() bool { return false }

func (mysqlEngine) CreateTableSuffix(d Dialect, t TableDesign, _ []string) string {
	if t.Comment != "" {
		return " COMMENT = " + Literal(d.Engine(), t.Comment)
	}
	return ""
}

func (mysqlEngine) InlineIntegerKey() bool { return false }
func (mysqlEngine) PrimaryKeyClause() bool { return true }
func (mysqlEngine) RebuildsToAlter() bool  { return false }

func (mysqlEngine) DropConstraintSQL(d Dialect, kind ConstraintKind, schema, table, name string) string {
	alter := "ALTER TABLE " + QualifiedName(d, schema, table)
	switch kind {
	case ConstraintForeignKey:
		return alter + " DROP FOREIGN KEY " + d.Quote(name)
	case ConstraintCheck:
		return alter + " DROP CHECK " + d.Quote(name)
	case ConstraintIndex:
		return "DROP INDEX " + d.Quote(name) + " ON " + QualifiedName(d, schema, table)
	}
	return alter + " DROP PRIMARY KEY"
}

func (mysqlEngine) UniqueAsConstraint() bool       { return true }
func (mysqlEngine) ReplacesPrimaryKeyAtOnce() bool { return false }

func (mysqlEngine) TableCommentSQL(d Dialect, schema, table, comment string) string {
	return "ALTER TABLE " + QualifiedName(d, schema, table) + " COMMENT = " + Literal(d.Engine(), comment)
}

func (mysqlEngine) ColumnCommentInline() bool           { return true }
func (mysqlEngine) HasComments() bool                   { return true }
func (mysqlEngine) KeepsColumnExtra() bool              { return true }
func (mysqlEngine) NotNullLast() bool                   { return false }
func (mysqlEngine) AutoIncrementSQL() string            { return "AUTO_INCREMENT" }
func (mysqlEngine) HasAutoNumbering() bool              { return true }
func (mysqlEngine) HasForeignKeys() bool                { return true }
func (mysqlEngine) HasForeignKeyActions() bool          { return true }
func (mysqlEngine) ForeignKeyNamesUniqueInSchema() bool { return true }
func (mysqlEngine) HasSecondaryIndexes() bool           { return true }
func (mysqlEngine) KeepsKeyNames() bool                 { return true }
func (mysqlEngine) NamesConstraintsItself() bool        { return false }
func (mysqlEngine) NamesTablesWithinSchema() bool       { return false }
func (mysqlEngine) IgnoresVarcharLength() bool          { return false }
func (mysqlEngine) KeysOfMadeTable() string             { return "" }
func (mysqlEngine) FixedKeysNote() string               { return "" }

func (mysqlEngine) ReadDesignExtras(ctx context.Context, d *DB, t *TableDesign) error {
	return readMySQLDesign(ctx, d, t, mysqlDefault, mysqlCatalog)
}

func (mysqlEngine) NormalizeModelTable(t *TableDesign) {
	// MySQL makes an index for a key, which it names as the key: the key
	// makes it again.
	t.Indexes = slices.DeleteFunc(t.Indexes, func(ix IndexDesign) bool {
		return slices.ContainsFunc(t.ForeignKeys, func(fk ForeignKeyDesign) bool {
			return fk.Name == ix.Name && slices.Equal(fk.Columns, ix.Columns[:min(len(fk.Columns), len(ix.Columns))])
		})
	})
}

func (mysqlEngine) TruncateToEmpty() bool { return false }

// readMySQLDesign reads the check constraints, and each column's default
// as an expression, which defaultOf writes from information_schema's, and
// what else MySQL keeps of it, c naming how the catalog is read.
func readMySQLDesign(ctx context.Context, d *DB, t *TableDesign, defaultOf func(def *string, dataType, extra string) string, c catalogColumns) error {
	err := scanRows(ctx, d.Catalog(), `SELECT COLUMN_NAME, DATA_TYPE, COLUMN_DEFAULT, EXTRA, COALESCE(CHARACTER_SET_NAME, ''), COALESCE(COLLATION_NAME, ''),
  COALESCE(GENERATION_EXPRESSION, '')
FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, []any{t.Schema, t.Name},
		func(scan func(...any) error) error {
			var name, dataType, extra, charset, collation, generation string
			var def *string
			if err := scan(&name, &dataType, &def, &extra, &charset, &collation, &generation); err != nil {
				return err
			}
			for i := range t.Columns {
				if t.Columns[i].Was != name {
					continue
				}
				c := &t.Columns[i]
				c.Default = defaultOf(def, dataType, extra)
				c.Generated = generation != ""
				var more []string
				if charset != "" {
					more = append(more, "CHARACTER SET "+charset+" COLLATE "+collation)
				}
				if m := mysqlOnUpdate.FindString(extra); m != "" {
					more = append(more, m)
				}
				if strings.Contains(strings.ToUpper(extra), "INVISIBLE") {
					more = append(more, "INVISIBLE")
				}
				c.Extra = strings.Join(more, " ")
			}
			return nil
		})
	if err != nil {
		return err
	}
	return readChecks(ctx, d, t, `SELECT cc.CONSTRAINT_NAME, cc.CHECK_CLAUSE
FROM information_schema.TABLE_CONSTRAINTS tc
JOIN information_schema.CHECK_CONSTRAINTS cc ON cc.CONSTRAINT_SCHEMA = tc.CONSTRAINT_SCHEMA AND cc.CONSTRAINT_NAME = tc.CONSTRAINT_NAME`+c.checkJoin+`
WHERE tc.TABLE_SCHEMA = ? AND tc.TABLE_NAME = ? AND tc.CONSTRAINT_TYPE = 'CHECK' ORDER BY cc.CONSTRAINT_NAME`)
}

var (
	mysqlOnUpdate  = regexp.MustCompile(`(?i)on update current_timestamp(\(\d\))?`)
	mysqlTimestamp = regexp.MustCompile(`(?i)^current_timestamp(\(\d?\))?$`)
	mysqlNumber    = regexp.MustCompile(`^-?\d+(\.\d+)?([eE][-+]?\d+)?$`)
	mysqlNumeric   = map[string]bool{"tinyint": true, "smallint": true, "mediumint": true, "int": true, "bigint": true,
		"decimal": true, "float": true, "double": true, "year": true}
)

// mysqlDefault writes a default as information_schema gives it as an
// expression: a literal is quoted there only when MySQL computes it.
func mysqlDefault(def *string, dataType, extra string) string {
	switch {
	case def == nil:
		return ""
	case strings.Contains(strings.ToUpper(extra), "DEFAULT_GENERATED") && !mysqlTimestamp.MatchString(*def):
		return "(" + *def + ")"
	case mysqlTimestamp.MatchString(*def), dataType == "bit" && strings.HasPrefix(*def, "b'"):
		return *def
	case mysqlNumeric[dataType] && mysqlNumber.MatchString(*def):
		return *def
	}
	return Literal(MySQL, *def)
}
