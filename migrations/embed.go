package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 44 // 00044_worker_replicas.sql
