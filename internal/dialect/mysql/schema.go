package mysql

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/guiyomh/charlatan/internal/dialect/sqlutil"
	"github.com/guiyomh/charlatan/internal/schema"
)

// ReadSchema implements app.SchemaReader for the tables of the DSN's database.
func (d *DB) ReadSchema(ctx context.Context) (*schema.Schema, error) {
	sch := &schema.Schema{}
	byName := map[string]*schema.Table{}

	err := sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		t := &schema.Table{}
		if err := sqlutil.Scan(rows, &t.Name); err != nil {
			return err
		}
		sch.Tables = append(sch.Tables, t)
		byName[t.Name] = t

		return nil
	}, `SELECT TABLE_NAME FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = DATABASE() AND TABLE_TYPE = 'BASE TABLE' ORDER BY TABLE_NAME`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	err = sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		var (
			table string
			c     schema.Column
		)
		if err := sqlutil.Scan(rows, &table, &c.Name, &c.Type, &c.Nullable, &c.HasDefault); err != nil {
			return err
		}
		if t := byName[table]; t != nil {
			t.Columns = append(t.Columns, c)
		}

		return nil
	}, `SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE = 'YES',
			COLUMN_DEFAULT IS NOT NULL OR EXTRA LIKE '%auto_increment%' OR EXTRA LIKE '%GENERATED%'
		FROM information_schema.COLUMNS
		WHERE TABLE_SCHEMA = DATABASE()
		ORDER BY TABLE_NAME, ORDINAL_POSITION`)
	if err != nil {
		return nil, fmt.Errorf("read columns: %w", err)
	}

	lastFK := ""
	err = sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		var (
			table, constraint, column string
			refTable, refColumn       sql.NullString
		)
		if err := sqlutil.Scan(rows, &table, &constraint, &column, &refTable, &refColumn); err != nil {
			return err
		}
		t := byName[table]
		switch {
		case t == nil:
		case constraint == "PRIMARY":
			t.PrimaryKey = append(t.PrimaryKey, column)
		case refTable.Valid:
			key := table + "." + constraint
			if key != lastFK {
				t.ForeignKeys = append(t.ForeignKeys, schema.ForeignKey{RefTable: refTable.String})
				lastFK = key
			}
			fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
			fk.Columns = append(fk.Columns, column)
			fk.RefColumns = append(fk.RefColumns, refColumn.String)
		}

		return nil
	}, `SELECT TABLE_NAME, CONSTRAINT_NAME, COLUMN_NAME, REFERENCED_TABLE_NAME, REFERENCED_COLUMN_NAME
		FROM information_schema.KEY_COLUMN_USAGE
		WHERE TABLE_SCHEMA = DATABASE()
		ORDER BY TABLE_NAME, CONSTRAINT_NAME, ORDINAL_POSITION`)
	if err != nil {
		return nil, fmt.Errorf("read keys: %w", err)
	}

	d.schema = sch

	return sch, nil
}
