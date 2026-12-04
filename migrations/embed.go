package migrations

import "embed"

// FS embeds all SQL migration files into the binary.
//
//go:embed *.sql
var FS embed.FS
