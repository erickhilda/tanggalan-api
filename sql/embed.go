package sqlfiles

import "embed"

//go:embed schema/*.sql
var SchemaFS embed.FS
