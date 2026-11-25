package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var embedded embed.FS

var staticFS, _ = fs.Sub(embedded, "static")
