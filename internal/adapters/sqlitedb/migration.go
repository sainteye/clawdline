package sqlitedb

import (
	"database/sql"
	"fmt"
)

// HasColumn reports whether table already has column.
func HasColumn(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// EnsureColumn applies a column migration only if the column is absent.
func EnsureColumn(db *sql.DB, table, column, ddl string) error {
	has, err := HasColumn(db, table, column)
	if err != nil || has {
		return err
	}
	if _, err := db.Exec(ddl); err != nil {
		return fmt.Errorf("%s.%s: %w", table, column, err)
	}
	return nil
}

// ApplyDDL executes schema statements in order, stopping at the first error.
func ApplyDDL(db *sql.DB, schemas ...string) error {
	for _, ddl := range schemas {
		if _, err := db.Exec(ddl); err != nil {
			return err
		}
	}
	return nil
}
