package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 34 // 00034_container_read_only_volumes.sql
