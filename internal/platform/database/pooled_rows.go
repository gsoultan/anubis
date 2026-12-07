package database

import (
	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2/runtime"
)

// pooledRows gives its borrowed connection back to the pool once the rows
// are closed. Release is idempotent, so a second Close is harmless.
type pooledRows struct {
	runtime.Rows
	conn *caduceus.PoolConn
}

func (r *pooledRows) Close() {
	r.Rows.Close()
	r.conn.Release()
}
