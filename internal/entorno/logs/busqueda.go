package logs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// ErrConsulta es una consulta de búsqueda que no sirve (vacía, con salto de línea).
var ErrConsulta = errors.New("consulta de búsqueda inválida")

// topeBloque es lo que se lee de un archivo por vuelta al buscar. Una línea más
// larga que esto no se parte en dos para buscarla: se busca por trozos y una
// coincidencia justo en el corte se puede perder (no pasa con líneas normales).
const topeBloque = 1 << 20

// Consulta es una búsqueda de texto literal en los logs.
type Consulta struct {
	Texto string
	// Sensible distingue mayúsculas de minúsculas. Si no, la comparación ignora
	// mayúsculas solo en ASCII (el resto de caracteres se compara tal cual).
	Sensible bool
	// Miembro limita la búsqueda a una fuente ("" = todas).
	Miembro string
	// Nivel deja solo las líneas de ese nivel o más graves ("" = cualquiera).
	Nivel string
	// Limite son las coincidencias que se devuelven como máximo (0 = 200).
	Limite int
}

// MaxLimite es el tope de coincidencias que se devuelven en una búsqueda.
const MaxLimite = 2000

func (c Consulta) limite() int {
	switch {
	case c.Limite <= 0:
		return 200
	case c.Limite > MaxLimite:
		return MaxLimite
	}
	return c.Limite
}

func (c Consulta) validar() error {
	if c.Texto == "" || strings.ContainsAny(c.Texto, "\r\n") {
		return ErrConsulta
	}
	f := Filtro{Nivel: c.Nivel}
	if !f.Valido() {
		return ErrConsulta
	}
	return nil
}

// Coincidencia es una línea que contiene lo buscado.
type Coincidencia struct {
	Miembro string `json:"miembro"`
	// Linea es el número de línea (desde 1) en el archivo del miembro; 0 si la
	// coincidencia viene del anillo en memoria (fuentes sin archivo).
	Linea int `json:"linea,omitempty"`
	// Offset es la posición en bytes del comienzo de la línea en el archivo.
	Offset int64 `json:"offset,omitempty"`
	// Seq es el de la línea en el anillo (solo si viene de memoria).
	Seq   uint64 `json:"seq,omitempty"`
	Nivel string `json:"nivel,omitempty"`
	Texto string `json:"texto"`
}

// Resultado de una búsqueda.
type Resultado struct {
	Coincidencias []Coincidencia `json:"coincidencias"`
	// Truncado es verdadero si había más coincidencias que el límite.
	Truncado bool `json:"truncado"`
	// Bytes son los bytes de archivo que se recorrieron.
	Bytes int64 `json:"bytes"`
	// Ms es lo que tardó la búsqueda.
	Ms float64 `json:"ms"`
}

// minusculasASCII copia src en dst pasando A-Z a a-z. dst debe tener al menos len(src).
func minusculasASCII(dst, src []byte) {
	for i, c := range src {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		dst[i] = c
	}
}

// buscarArchivo recorre el archivo de principio a fin y llama a emitir con cada
// línea que contiene la aguja, en orden, una vez por línea. Se detiene cuando
// emitir devuelve false o el contexto se cancela. Devuelve los bytes leídos.
//
// Lee por bloques de topeBloque cortados en el último salto de línea y busca con
// bytes.Index sobre el bloque entero (no línea por línea), que es lo que lo
// mantiene en cientos de MB por segundo; el número de línea sale de contar
// saltos con bytes.Count entre coincidencias.
func buscarArchivo(ctx context.Context, ruta string, aguja []byte, sensible bool, emitir func(linea int, offset int64, texto []byte) bool) (int64, error) {
	f, err := os.Open(ruta)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	if !sensible {
		aguja = append([]byte(nil), aguja...)
		minusculasASCII(aguja, aguja)
	}
	buf := make([]byte, topeBloque+len(aguja))
	var bajo []byte
	if !sensible {
		bajo = make([]byte, len(buf))
	}
	var (
		leidos  int64
		base    int64 // posición en el archivo del primer byte de buf
		lineas  = 1   // número de la línea que empieza en buf[0]
		cargado int   // bytes válidos en buf
	)
	for {
		if err := ctx.Err(); err != nil {
			return leidos, err
		}
		n, err := io.ReadFull(f, buf[cargado:])
		leidos += int64(n)
		cargado += n
		final := err == io.EOF || err == io.ErrUnexpectedEOF
		if err != nil && !final {
			return leidos, err
		}
		datos := buf[:cargado]
		// El bloque se corta en la última línea completa; el resto vuelve al comienzo.
		corte := len(datos)
		if !final {
			if i := bytes.LastIndexByte(datos, '\n'); i >= 0 {
				corte = i + 1
			}
		}
		bloque := datos[:corte]
		pajar := bloque
		if !sensible {
			minusculasASCII(bajo[:corte], bloque)
			pajar = bajo[:corte]
		}
		contado := 0 // posición hasta la que ya se contaron saltos
		for pos := 0; pos < len(pajar); {
			i := bytes.Index(pajar[pos:], aguja)
			if i < 0 {
				break
			}
			i += pos
			ini := bytes.LastIndexByte(bloque[:i], '\n') + 1
			fin := bytes.IndexByte(bloque[i:], '\n')
			if fin < 0 {
				fin = len(bloque)
			} else {
				fin += i
			}
			lineas += bytes.Count(bloque[contado:ini], []byte{'\n'})
			contado = ini
			texto := bytes.TrimSuffix(bloque[ini:fin], []byte{'\r'})
			if !emitir(lineas, base+int64(ini), texto) {
				return leidos, nil
			}
			pos = fin + 1
		}
		lineas += bytes.Count(bloque[contado:], []byte{'\n'})
		if final {
			return leidos, nil
		}
		base += int64(corte)
		cargado = copy(buf, datos[corte:])
	}
}

// contieneASCII dice si s contiene aguja, ignorando mayúsculas ASCII si !sensible.
// La aguja ya viene en minúsculas cuando !sensible.
func contieneASCII(s, aguja string, sensible bool) bool {
	if sensible {
		return strings.Contains(s, aguja)
	}
	b := make([]byte, len(s))
	minusculasASCII(b, []byte(s))
	return bytes.Contains(b, []byte(aguja))
}

// BuscarArchivo busca en un archivo suelto (sin colección): las coincidencias
// con su número de línea y offset, hasta el límite de la consulta. Un archivo
// que no existe no es un error: no tiene coincidencias.
func BuscarArchivo(ctx context.Context, ruta, miembro string, c Consulta) (Resultado, error) {
	if err := c.validar(); err != nil {
		return Resultado{}, err
	}
	ini := time.Now()
	res := Resultado{Coincidencias: []Coincidencia{}}
	if err := buscarEn(ctx, &res, ruta, miembro, c, c.limite()); err != nil {
		return res, err
	}
	res.Ms = float64(time.Since(ini).Microseconds()) / 1000
	return res, nil
}

// buscarEn suma a res las coincidencias de un archivo, respetando lo que falta del límite.
func buscarEn(ctx context.Context, res *Resultado, ruta, miembro string, c Consulta, limite int) error {
	filtro := Filtro{Nivel: c.Nivel}
	n, err := buscarArchivo(ctx, ruta, []byte(c.Texto), c.Sensible, func(linea int, offset int64, texto []byte) bool {
		nivel := clasificarBytes(texto)
		if !nivelAlcanza(nivel, filtro.Nivel) {
			return true
		}
		if len(res.Coincidencias) >= limite {
			res.Truncado = true
			return false
		}
		res.Coincidencias = append(res.Coincidencias, Coincidencia{
			Miembro: miembro, Linea: linea, Offset: offset, Nivel: nivel, Texto: recortar(string(texto)),
		})
		return true
	})
	res.Bytes += n
	return err
}
