package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 55 // 00055_task_watches.sql
