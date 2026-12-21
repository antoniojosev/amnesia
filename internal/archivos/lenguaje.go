package archivos

import (
	"path/filepath"
	"strings"
)

var porExt = map[string]string{
	".go": "go", ".ts": "typescript", ".tsx": "tsx", ".js": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".jsx": "jsx", ".json": "json", ".css": "css", ".html": "html", ".htm": "html", ".vue": "html", ".md": "markdown",
	".py": "python", ".php": "php", ".yaml": "yaml", ".yml": "yaml", ".sql": "sql", ".sh": "shell", ".bash": "shell",
	".toml": "toml", ".rs": "rust", ".java": "java", ".xml": "xml", ".svg": "xml",
}

// Lenguaje deduce el lenguaje (id corto) de la extensión; "texto" si no se conoce.
func Lenguaje(ruta string) string {
	base := filepath.Base(ruta)
	switch base {
	case "Makefile":
		return "makefile"
	case "Dockerfile":
		return "dockerfile"
	}
	if l, ok := porExt[strings.ToLower(filepath.Ext(base))]; ok {
		return l
	}
	return "texto"
}
