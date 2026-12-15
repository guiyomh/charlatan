package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/guiyomh/charlatan/internal/schema"
)

// ReadSchema implements app.SchemaReader for the tables of the current schema.
func (d *DB) ReadSchema(ctx context.Context) (*schema.Schema, error) {
	rows, err := d.conn.Query(ctx, `
		SELECT c.oid, c.relname
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = current_schema() AND c.relkind IN ('r', 'p')
		ORDER BY c.relname`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	type rel struct {
		OID  uint32
		Name string
	}
	rels, err := pgx.CollectRows(rows, pgx.RowToStructByPos[rel])
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}

	sch := &schema.Schema{}
	for _, r := range rels {
		t, err := d.readTable(ctx, r.OID, r.Name)
		if err != nil {
			return nil, err
		}
		sch.Tables = append(sch.Tables, t)
	}
	d.schema = sch

	return sch, nil
}

func (d *DB) readTable(ctx context.Context, oid uint32, name string) (*schema.Table, error) {
	t := &schema.Table{Name: name}

	rows, err := d.conn.Query(ctx, `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod), NOT a.attnotnull,
		       a.atthasdef OR a.attidentity <> '' OR a.attgenerated <> ''
		FROM pg_attribute a
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
		ORDER BY a.attnum`, oid)
	if err != nil {
		return nil, fmt.Errorf("read columns of %s: %w", name, err)
	}
	// Columns are selected in the order of the schema.Column fields.
	t.Columns, err = pgx.CollectRows(rows, pgx.RowToStructByPos[schema.Column])
	if err != nil {
		return nil, fmt.Errorf("read columns of %s: %w", name, err)
	}

	rows, err = d.conn.Query(ctx, `
		SELECT a.attname
		FROM pg_index i
		CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord)
		JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		WHERE i.indrelid = $1 AND i.indisprimary
		ORDER BY k.ord`, oid)
	if err != nil {
		return nil, fmt.Errorf("read primary key of %s: %w", name, err)
	}
	if t.PrimaryKey, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		return nil, fmt.Errorf("read primary key of %s: %w", name, err)
	}

	if t.ForeignKeys, err = d.readForeignKeys(ctx, oid, name); err != nil {
		return nil, err
	}

	return t, nil
}

func (d *DB) readForeignKeys(ctx context.Context, oid uint32, name string) ([]schema.ForeignKey, error) {
	rows, err := d.conn.Query(ctx, `
		SELECT con.conname, ref.relname, a.attname, ra.attname
		FROM pg_constraint con
		JOIN pg_class ref ON ref.oid = con.confrelid
		CROSS JOIN LATERAL unnest(con.conkey, con.confkey) WITH ORDINALITY AS k(col, refcol, ord)
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.col
		JOIN pg_attribute ra ON ra.attrelid = con.confrelid AND ra.attnum = k.refcol
		WHERE con.conrelid = $1 AND con.contype = 'f'
		ORDER BY con.conname, k.ord`, oid)
	if err != nil {
		return nil, fmt.Errorf("read foreign keys of %s: %w", name, err)
	}
	type part struct{ Constraint, Ref, Col, RefCol string }
	parts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[part])
	if err != nil {
		return nil, fmt.Errorf("read foreign keys of %s: %w", name, err)
	}

	var fks []schema.ForeignKey
	last := ""
	for _, p := range parts {
		if p.Constraint != last || len(fks) == 0 {
			fks = append(fks, schema.ForeignKey{RefTable: p.Ref})
			last = p.Constraint
		}
		fk := &fks[len(fks)-1]
		fk.Columns = append(fk.Columns, p.Col)
		fk.RefColumns = append(fk.RefColumns, p.RefCol)
	}

	return fks, nil
}
