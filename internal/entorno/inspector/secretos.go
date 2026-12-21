package inspector

import (
	"net/http"
	"sync"
)

// maxSecretos es cuántas peticiones con cabeceras o consulta sensibles recuerda el
// inspector en memoria (las más recientes). Con 1000 peticiones por entorno
// guardadas, repetir una más vieja pide los valores a la persona.
const maxSecretos = 2000

// secretos guarda en memoria, y solo en memoria, los valores reales de las
// cabeceras sensibles de las peticiones guardadas (Authorization, Cookie,
// tokens…) y la ruta con la consulta real cuando esta lleva valores sensibles
// («?token=…»). El disco (inspector.db) lleva ambas enmascaradas: un secreto no
// se persiste. Se pierden al reiniciar el daemon, al borrar lo
// guardado del entorno y, de las más viejas, al pasar de maxSecretos.
type secretos struct {
	mu    sync.Mutex
	por   map[int64]secretosDe
	orden []int64 // ids por orden de entrada
}

type secretosDe struct {
	slug string
	cab  http.Header
	// ruta es la ruta con la consulta real, solo si la consulta llevaba valores
	// sensibles (vacía si no: entonces la guardada ya es la real).
	ruta string
}

func nuevosSecretos() *secretos { return &secretos{por: map[int64]secretosDe{}} }

// separar parte las cabeceras de una petición: lo que va al disco (los valores
// sensibles tapados) y los valores sensibles reales. h no se modifica.
func separar(h http.Header) (publicas, sensibles http.Header) {
	for k, vs := range h {
		if sensible(k) {
			if sensibles == nil {
				sensibles = http.Header{}
			}
			sensibles[k] = append([]string(nil), vs...)
		}
	}
	if sensibles == nil {
		return h, nil
	}
	return enmascararCabeceras(h), sensibles
}

// guardar recuerda los valores sensibles de la petición id: cabeceras y, si la
// consulta los llevaba, la ruta real.
func (s *secretos) guardar(id int64, slug string, cab http.Header, ruta string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.por[id] = secretosDe{slug: slug, cab: cab, ruta: ruta}
	s.orden = append(s.orden, id)
	for len(s.por) > maxSecretos && len(s.orden) > 0 {
		delete(s.por, s.orden[0])
		s.orden = s.orden[1:]
	}
}

// de devuelve una copia de los valores sensibles recordados de la petición id
// del entorno (nil si ya no están).
func (s *secretos) de(slug string, id int64) http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.por[id]
	if !ok || d.slug != slug {
		return nil
	}
	return d.cab.Clone()
}

// rutaReal devuelve la ruta con la consulta real de la petición id del entorno,
// si el inspector la recuerda.
func (s *secretos) rutaReal(slug string, id int64) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.por[id]
	if !ok || d.slug != slug || d.ruta == "" {
		return "", false
	}
	return d.ruta, true
}

// olvidar suelta todo lo recordado del entorno.
func (s *secretos) olvidar(slug string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, d := range s.por {
		if d.slug == slug {
			delete(s.por, id)
		}
	}
	vivos := s.orden[:0]
	for _, id := range s.orden {
		if _, ok := s.por[id]; ok {
			vivos = append(vivos, id)
		}
	}
	s.orden = vivos
}
