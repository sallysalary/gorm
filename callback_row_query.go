package gorm

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
)

// Define callbacks for row query
func init() {
	DefaultCallback.RowQuery().Register("gorm:row_query", rowQueryCallback)
}

type RowQueryResult struct {
	Row *sql.Row
}

type RowsQueryResult struct {
	Rows  *sql.Rows
	Error error
}

// queryCallback used to query data from database
func rowQueryCallback(scope *Scope) {
	if result, ok := scope.InstanceGet("row_query_result"); ok {
		scope.prepareQuerySQL()

		if scope.HasError() {
			if rowResult, ok := result.(*RowQueryResult); ok {
				rowResult.Row = errorRow(scope.db.Error)
			} else if rowsResult, ok := result.(*RowsQueryResult); ok {
				rowsResult.Error = scope.db.Error
			}
			return
		}

		if str, ok := scope.Get("gorm:query_hint"); ok {
			scope.SQL = fmt.Sprint(str) + scope.SQL
		}

		if rowResult, ok := result.(*RowQueryResult); ok {
			rowResult.Row = scope.SQLDB().QueryRow(scope.SQL, scope.SQLVars...)
		} else if rowsResult, ok := result.(*RowsQueryResult); ok {
			rowsResult.Rows, rowsResult.Error = scope.SQLDB().Query(scope.SQL, scope.SQLVars...)
		}
	}
}

// errorRow returns a *sql.Row whose Scan and Err report err. database/sql has no
// exported way to build one, so it is obtained from a connector that always fails
// with err; no statement reaches any real database.
func errorRow(err error) *sql.Row {
	db := sql.OpenDB(errorConnector{err: err})
	defer db.Close()
	return db.QueryRow("")
}

type errorConnector struct {
	err error
}

func (c errorConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, c.err
}

func (c errorConnector) Driver() driver.Driver {
	return errorDriver(c)
}

type errorDriver struct {
	err error
}

func (d errorDriver) Open(string) (driver.Conn, error) {
	return nil, d.err
}
