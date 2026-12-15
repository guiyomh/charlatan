package sqlserver

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/guiyomh/charlatan/internal/dialect/sqlutil"
	"github.com/guiyomh/charlatan/internal/schema"
)

// ReadSchema implements app.SchemaReader for the tables of the user's default schema.
func (d *DB) ReadSchema(ctx context.Context) (*schema.Schema, error) {
	sch := &schema.Schema{}
	byID := map[int64]*schema.Table{}
	identity := map[string]bool{}

	err := sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		var id int64
		t := &schema.Table{}
		if err := sqlutil.Scan(rows, &id, &t.Name); err != nil {
			return err
		}
		sch.Tables = append(sch.Tables, t)
		byID[id] = t

		return nil
	}, `SELECT object_id, name FROM sys.tables WHERE schema_id = SCHEMA_ID() ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	err = sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		var (
			id         int64
			c          schema.Column
			isIdentity bool
		)
		if err := sqlutil.Scan(rows, &id, &c.Name, &c.Type, &c.Nullable, &c.HasDefault, &isIdentity); err != nil {
			return err
		}
		if t := byID[id]; t != nil {
			t.Columns = append(t.Columns, c)
			if isIdentity {
				identity[t.Name] = true
			}
		}

		return nil
	}, `SELECT c.object_id, c.name, TYPE_NAME(c.user_type_id), c.is_nullable,
			CAST(CASE WHEN c.default_object_id <> 0 OR c.is_identity = 1 OR c.is_computed = 1 THEN 1 ELSE 0 END AS bit),
			c.is_identity
		FROM sys.columns c JOIN sys.tables t ON t.object_id = c.object_id
		WHERE t.schema_id = SCHEMA_ID()
		ORDER BY c.object_id, c.column_id`)
	if err != nil {
		return nil, fmt.Errorf("read columns: %w", err)
	}

	err = sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		var (
			id     int64
			column string
		)
		if err := sqlutil.Scan(rows, &id, &column); err != nil {
			return err
		}
		if t := byID[id]; t != nil {
			t.PrimaryKey = append(t.PrimaryKey, column)
		}

		return nil
	}, `SELECT i.object_id, c.name
		FROM sys.indexes i
		JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		JOIN sys.tables t ON t.object_id = i.object_id
		WHERE i.is_primary_key = 1 AND t.schema_id = SCHEMA_ID()
		ORDER BY i.object_id, ic.key_ordinal`)
	if err != nil {
		return nil, fmt.Errorf("read primary keys: %w", err)
	}

	var lastFK int64 = -1
	err = sqlutil.Each(ctx, d.db, func(rows *sql.Rows) error {
		var (
			id, fkID         int64
			ref, col, refCol string
		)
		if err := sqlutil.Scan(rows, &id, &fkID, &ref, &col, &refCol); err != nil {
			return err
		}
		t := byID[id]
		if t == nil {
			return nil
		}
		if fkID != lastFK {
			t.ForeignKeys = append(t.ForeignKeys, schema.ForeignKey{RefTable: ref})
			lastFK = fkID
		}
		fk := &t.ForeignKeys[len(t.ForeignKeys)-1]
		fk.Columns = append(fk.Columns, col)
		fk.RefColumns = append(fk.RefColumns, refCol)

		return nil
	}, `SELECT fkc.parent_object_id, fkc.constraint_object_id, OBJECT_NAME(fkc.referenced_object_id), pc.name, rc.name
		FROM sys.foreign_key_columns fkc
		JOIN sys.columns pc ON pc.object_id = fkc.parent_object_id AND pc.column_id = fkc.parent_column_id
		JOIN sys.columns rc ON rc.object_id = fkc.referenced_object_id AND rc.column_id = fkc.referenced_column_id
		JOIN sys.tables t ON t.object_id = fkc.parent_object_id
		WHERE t.schema_id = SCHEMA_ID()
		ORDER BY fkc.parent_object_id, fkc.constraint_object_id, fkc.constraint_column_id`)
	if err != nil {
		return nil, fmt.Errorf("read foreign keys: %w", err)
	}

	d.schema = sch
	d.identity = identity

	return sch, nil
}
