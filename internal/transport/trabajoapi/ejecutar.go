package trabajoapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/antoniojosev/amnesia/internal/app"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// registrarEjecutar monta POST /api/tableros/{t}/tarjetas/{id}/ejecutar
// {"argv": [...], "plazo_s": n}: corre un comando (sin shell) en el worktree de la
// tarjeta con el entorno de su workspace y devuelve código y salida. Lo
// destructivo se rechaza. general_access solo lo deja al asistente con full.
func registrarEjecutar(mux *http.ServeMux, tr *app.Trabajo) {
	mux.HandleFunc("POST /api/tableros/{t}/tarjetas/{id}/ejecutar", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Argv   []string `json:"argv"`
			PlazoS int      `json:"plazo_s"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			responder(w, http.StatusBadRequest, map[string]string{"error": "cuerpo inválido: {\"argv\": [\"comando\", \"arg\"…]}"})
			return
		}
		res, err := tr.EjecutarEnTarjeta(r.Context(), r.PathValue("t"), r.PathValue("id"), p.Argv, time.Duration(p.PlazoS)*time.Second)
		if err != nil {
			codigo := http.StatusInternalServerError
			switch {
			case errors.Is(err, app.ErrDestructivo):
				codigo = http.StatusForbidden
			case errors.Is(err, app.ErrDirInvalido):
				codigo = http.StatusBadRequest
			case errors.Is(err, app.ErrSinWorkspace), errors.Is(err, domain.ErrTarjetaNoExiste):
				codigo = http.StatusNotFound
			case errors.Is(err, app.ErrSinWorktree):
				codigo = http.StatusConflict
			}
			responder(w, codigo, map[string]string{"error": err.Error()})
			return
		}
		responder(w, http.StatusOK, res)
	})
}
