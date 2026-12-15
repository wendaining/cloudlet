package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 51 // 00051_work_evaluations.sql
