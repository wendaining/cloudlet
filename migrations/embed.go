package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 48 // 00048_goal_reviews.sql
