package database

import (
	"context"

	"github.com/gsoultan/caduceus"
	"github.com/gsoultan/storm/v2/runtime/caduceusdrv"
)

// NewPool opens the pool every adapter runs on. The URL is read as pgxpool
// read it (pool_max_conns and the rest), and each connection asks for result
// columns in the formats storm's generated scanners decode.
func NewPool(ctx context.Context, url string) (*caduceus.Pool, error) {
	cfg, err := PoolConfig(url)
	if err != nil {
		return nil, err
	}
	return caduceus.NewPoolConfig(ctx, cfg)
}

// PoolConfig parses url into a pool configuration with storm's result
// formats, for a caller that sets more before opening it.
func PoolConfig(url string) (*caduceus.PoolConfig, error) {
	cfg, err := caduceus.ParsePoolConfig(url)
	if err != nil {
		return nil, err
	}
	cfg.Options.ResultFormat = caduceusdrv.ResultFormat
	return cfg, nil
}

// Connect opens one dedicated connection, for work that needs session state
// held throughout: the migration runner's advisory lock.
func Connect(ctx context.Context, url string) (*caduceus.Conn, error) {
	opts, err := caduceus.ParseOptions(url)
	if err != nil {
		return nil, err
	}
	opts.ResultFormat = caduceusdrv.ResultFormat
	return caduceus.Connect(ctx, url, opts)
}
