package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 38 // 00038_evolutions.sql
