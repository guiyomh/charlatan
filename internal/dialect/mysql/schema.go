package mysql

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/guiyomh/charlatan/internal/schema"
)

// ReadSchema implements app.SchemaReader for the tables of the DSN's database.
func (d *DB) ReadSchema(ctx context.Context) (*schema.Schema, error) {
	sch := &schema.Schema{}
	byName := map[string]*schema.Table{}

	err := d.each(ctx, func(rows *sql.Rows) error {
		t := &schema.Table{}
		if err := scanRow(rows, &t.Name); err != nil {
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

	err = d.each(ctx, func(rows *sql.Rows) error {
		var (
			table string
			c     schema.Column
		)
		if err := scanRow(rows, &table, &c.Name, &c.Type, &c.Nullable, &c.HasDefault); err != nil {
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
	err = d.each(ctx, func(rows *sql.Rows) error {
		var (
			table, constraint, column string
			refTable, refColumn       sql.NullString
		)
		if err := scanRow(rows, &table, &constraint, &column, &refTable, &refColumn); err != nil {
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

// each runs a query and calls scan for every row.
func (d *DB) each(ctx context.Context, scan func(*sql.Rows) error, query string, args ...any) error {
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("query: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read rows: %w", err)
	}

	return nil
}

func scanRow(rows *sql.Rows, dest ...any) error {
	if err := rows.Scan(dest...); err != nil {
		return fmt.Errorf("scan row: %w", err)
	}

	return nil
}
