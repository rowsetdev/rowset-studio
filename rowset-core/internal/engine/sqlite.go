package engine

import (
	"context"
	"database/sql"

	_ "modernc.org/sqlite"
)

func sqliteSchema(ctx context.Context, db *sql.DB, result Schema) (Schema, error) {
	rows, err := db.QueryContext(ctx, `SELECT name,type,tbl_name FROM main.sqlite_schema WHERE type IN ('table','view','trigger') AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return result, err
	}
	type object struct{ name, kind, table string }
	var objects []object
	for rows.Next() {
		var o object
		if err = rows.Scan(&o.name, &o.kind, &o.table); err != nil {
			rows.Close()
			return result, err
		}
		objects = append(objects, o)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	for _, o := range objects {
		if o.kind == "trigger" {
			result.Triggers = append(result.Triggers, Trigger{Schema: "main", Name: o.name, Table: o.table})
			continue
		}
		key := tableKey("main", o.name)
		result.Tables[key] = []Column{}
		result.Views[key] = o.kind == "view"
		cols, err := db.QueryContext(ctx, `SELECT name,type,"notnull",dflt_value,pk,hidden FROM pragma_table_xinfo(?, 'main') ORDER BY cid`, o.name)
		if err != nil {
			return result, err
		}
		for cols.Next() {
			var name, kind string
			var notnull, pk, hidden int
			var def sql.NullString
			if err = cols.Scan(&name, &kind, &notnull, &def, &pk, &hidden); err != nil {
				cols.Close()
				return result, err
			}
			generated := ""
			if hidden >= 2 {
				generated = "generated (see DDL)"
			}
			result.Tables[key] = append(result.Tables[key], Column{Schema: "main", Table: o.name, Name: name, DataType: kind, Nullable: notnull == 0, PrimaryKey: pk > 0, Default: def.String, Generated: generated})
		}
		err = cols.Err()
		cols.Close()
		if err != nil {
			return result, err
		}
		indexes, err := db.QueryContext(ctx, `SELECT name,"unique",origin FROM pragma_index_list(?, 'main') ORDER BY seq`, o.name)
		if err != nil {
			return result, err
		}
		var ix []Index
		for indexes.Next() {
			var i Index
			var origin string
			if err = indexes.Scan(&i.Name, &i.Unique, &origin); err != nil {
				indexes.Close()
				return result, err
			}
			i.Primary = origin == "pk"
			ix = append(ix, i)
		}
		err = indexes.Err()
		indexes.Close()
		if err != nil {
			return result, err
		}
		for n := range ix {
			cols, err := db.QueryContext(ctx, `SELECT COALESCE(name,'<expression>') FROM pragma_index_info(?, 'main') ORDER BY seqno`, ix[n].Name)
			if err != nil {
				return result, err
			}
			for cols.Next() {
				var name string
				if err = cols.Scan(&name); err != nil {
					cols.Close()
					return result, err
				}
				ix[n].Columns = append(ix[n].Columns, name)
			}
			err = cols.Err()
			cols.Close()
			if err != nil {
				return result, err
			}
		}
		result.Indexes[key] = ix
		fks, err := db.QueryContext(ctx, `SELECT "from","table",COALESCE("to",'') FROM pragma_foreign_key_list(?, 'main')`, o.name)
		if err != nil {
			return result, err
		}
		for fks.Next() {
			var from, table, to string
			if err = fks.Scan(&from, &table, &to); err != nil {
				fks.Close()
				return result, err
			}
			for n := range result.Tables[key] {
				if result.Tables[key][n].Name == from {
					result.Tables[key][n].References = tableKey("main", table) + "." + to
				}
			}
		}
		err = fks.Err()
		fks.Close()
		if err != nil {
			return result, err
		}
	}
	return result, nil
}
