//go:build !cgo

package engine

import (
	"context"
	"errors"
)

func CreateDuckDBDataset(context.Context, string, string, string) error {
	return errors.New("this build does not include DuckDB")
}

func WriteDuckDBParquet(context.Context, string, *RowStream, int) (int64, bool, error) {
	return 0, false, errors.New("this build does not include DuckDB")
}
