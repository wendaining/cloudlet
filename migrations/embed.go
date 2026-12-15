package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 52 // 00052_worker_stops.sql
