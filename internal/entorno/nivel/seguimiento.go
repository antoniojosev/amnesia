package nivel

import (
	"context"
	"sync"

	"github.com/antoniojosev/amnesia/internal/entorno/readiness"
)

// seguimiento es el estado vivo de un entorno que amnesia arrancó: el último
// veredicto, el aviso de cada cambio y la espera a que deje de estar
// arrancando. Lo comparten los niveles proceso y compose.
type seguimiento struct {
	alCambiar func(readiness.Resultado)

	mu       sync.Mutex
	res      readiness.Resultado
	resuelto chan struct{} // se cierra cuando el estado deja de ser Arrancando
	cerrado  bool          // resuelto ya se cerró
}

func nuevoSeguimiento(alCambiar func(readiness.Resultado)) *seguimiento {
	return &seguimiento{
		alCambiar: alCambiar,
		res:       readiness.Resultado{Estado: readiness.Arrancando},
		resuelto:  make(chan struct{}),
	}
}

// Estado devuelve el último estado conocido.
func (s *seguimiento) Estado() readiness.Resultado {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.res
}

// Esperar bloquea hasta que el entorno deja de estar arrancando (listo o caído)
// y devuelve ese estado, o hasta que ctx se cancele.
func (s *seguimiento) Esperar(ctx context.Context) (readiness.Resultado, error) {
	select {
	case <-s.resuelto:
		return s.Estado(), nil
	case <-ctx.Done():
		return s.Estado(), ctx.Err()
	}
}

// cambiar guarda el estado y avisa si cambió.
func (s *seguimiento) cambiar(r readiness.Resultado) {
	s.mu.Lock()
	if s.res == r {
		s.mu.Unlock()
		return
	}
	s.res = r
	if r.Estado != readiness.Arrancando && !s.cerrado {
		s.cerrado = true
		close(s.resuelto)
	}
	cb := s.alCambiar
	s.mu.Unlock()
	if cb != nil {
		cb(r)
	}
}
