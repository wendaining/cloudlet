package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 53 // 00053_evolutions.sql
