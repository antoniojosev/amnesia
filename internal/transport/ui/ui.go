// Package ui sirve la interfaz web embebida: archivos de web/dist y, para
// cualquier otra ruta que no sea de la API, index.html (navegación del cliente).
package ui

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// prefijosAPI son las rutas del daemon que no son de la interfaz.
var prefijosAPI = []string{"/api/", "/h/", "/hooks/", "/mcp"}

// EsDeLaInterfaz dice si la petición pide un archivo de la interfaz (o su
// index.html): eso no lleva datos y se sirve sin credencial, para que la página
// cargue y explique cómo entrar. Todo lo demás del daemon vive bajo prefijosAPI.
func EsDeLaInterfaz(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	for _, pre := range prefijosAPI {
		if strings.HasPrefix(r.URL.Path, pre) {
			return false
		}
	}
	return true
}

// Registrar monta la interfaz en "/". Las rutas de API inexistentes siguen
// dando 404 en vez de devolver la página.
func Registrar(mux *http.ServeMux, dist fs.FS) error {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return err
	}
	archivos := http.FileServerFS(sub)
	// "/" sin método: "GET /" chocaría con patrones sin método como /mcp o /h/{host}/….
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "método no permitido", http.StatusMethodNotAllowed)
			return
		}
		p := r.URL.Path
		for _, pre := range prefijosAPI {
			if strings.HasPrefix(p, pre) {
				http.NotFound(w, r)
				return
			}
		}
		limpio := strings.TrimPrefix(path.Clean(p), "/")
		if limpio != "" {
			if st, err := fs.Stat(sub, limpio); err == nil && !st.IsDir() {
				if strings.HasPrefix(limpio, "assets/") { // nombres con hash de Vite
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				archivos.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, sub, "index.html")
	})
	return nil
}
