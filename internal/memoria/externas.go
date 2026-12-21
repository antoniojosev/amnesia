package memoria

import "github.com/antoniojosev/amnesia/internal/domain"

// ResultadoExterna es el resultado que se anota a una sesión que no lanzó
// amnesia (la de un import) cuando se guarda ya terminada.
const ResultadoExterna = "terminada"

// IDArchivoValido dice si id sirve como nombre de archivo de transcript (sin
// separadores ni «..»): lo que se acepta como id de sesión de un archivo ajeno.
func IDArchivoValido(id string) bool { return idArchivo.MatchString(id) }

// RecortarTurno deja el turno con los topes de lo que se guarda (MaxPrompt,
// MaxRespuesta, MaxArchivos), igual que cuando lo arman los hooks.
func RecortarTurno(t domain.Turno) domain.Turno {
	t.Prompt = recortar(t.Prompt, MaxPrompt)
	t.Respuesta = recortar(t.Respuesta, MaxRespuesta)
	if len(t.Archivos) > MaxArchivos {
		t.Archivos = t.Archivos[:MaxArchivos]
	}
	return t
}
