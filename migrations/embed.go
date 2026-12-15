package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 46 // 00046_work_runs.sql
