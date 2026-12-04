package web

import "embed"

//go:embed index.html styles.css app.js i18n.js vendor
var FS embed.FS
