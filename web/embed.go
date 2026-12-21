// Package web embebe la interfaz compilada (web/dist, generada por `make web`).
package web

import "embed"

// Dist es el build de Vite.
//
//go:embed all:dist
var Dist embed.FS
