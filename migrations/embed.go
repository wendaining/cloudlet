package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 35 // 00035_container_recovery_attempts.sql
