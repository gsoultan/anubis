package database

import (
	"context"

	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2/runtime"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
)

// poolExecutor runs storm's statements on a caduceus pool, one borrowed
// connection per statement.
//
// storm's own caduceusdrv.Pool would do this too, but it speaks only storm's
// port; anubis also needs the pool's pgx-shaped surface (Exec, QueryRow,
// BeginTx with options, Acquire and Release, Stat) for the raw statements the
// migration runner, the gate's snapshot and the tests make. One caduceus pool
// serves both, so there is one set of connections and one set of limits.
//
// The connection goes back when the statement is done: at once for Exec,
// CopyFrom and Batch, and when the rows are closed for Query.
type poolExecutor struct{ p *caduceus.Pool }

var _ runtime.Executor = poolExecutor{}

func (e poolExecutor) Query(ctx context.Context, sql string, args []any) (runtime.Rows, error) {
	c, err := e.p.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := caduceusdrv.Conn{C: c.Conn}.Query(ctx, sql, args)
	if err != nil {
		c.Release()
		return nil, err
	}
	return &pooledRows{Rows: rows, conn: c}, nil
}

func (e poolExecutor) Exec(ctx context.Context, sql string, args []any) (int64, error) {
	c, err := e.p.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer c.Release()
	return caduceusdrv.Conn{C: c.Conn}.Exec(ctx, sql, args)
}

func (e poolExecutor) CopyFrom(ctx context.Context, table string, cols []string, src runtime.CopySource) (int64, error) {
	c, err := e.p.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer c.Release()
	return caduceusdrv.Conn{C: c.Conn}.CopyFrom(ctx, table, cols, src)
}

func (e poolExecutor) Batch(ctx context.Context, ops []runtime.BatchOp, each func(int, runtime.Rows, int64, error) error) error {
	c, err := e.p.Acquire(ctx)
	if err != nil {
		return err
	}
	defer c.Release()
	return caduceusdrv.Conn{C: c.Conn}.Batch(ctx, ops, each)
}
