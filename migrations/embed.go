package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 33 // 00033_container_observations.sql
