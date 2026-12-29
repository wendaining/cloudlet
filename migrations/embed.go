package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 58 // 00058_plan_reviews.sql
