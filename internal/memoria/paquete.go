package memoria

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// El paquete de SessionStart: lo que el agente recibe al abrir (y al compactar)
// una sesión. Se arma sin modelo, por secciones con tope en caracteres
// (domain.PesosPaquete), de modo que es reproducible y nunca supera el
// presupuesto del workspace (memoria.paquete_chars, 10 000 por defecto).

// ClaveConfig es la clave de meta donde se guarda lo que la persona fijó de la
// configuración de memoria del workspace (PUT .../memoria/config). Los campos que
// no fijó salen del bloque `memoria:` del yaml del workspace y, si tampoco están
// ahí, de los defectos de amnesia (ver Servicio.Config).
const ClaveConfig = "config_memoria"

const (
	maxLineaPaquete = 350  // caracteres de una línea (decisión, convención, problema)
	maxLineaSesion  = 1200 // un resumen de sesión es un párrafo; se reparte parejo entre los que haya
	minItemPaquete  = 30   // si ni el primer elemento cabe entero, se corta si quedan al menos estos
	maxSesionesPaq  = 3    // resúmenes de sesiones anteriores
	candidatosPaq   = 60   // observaciones que se leen por sección antes de acomodarlas
)

// Config devuelve la configuración de memoria del workspace con los valores
// por defecto aplicados. Tiene tres capas, de menor a mayor prioridad: los
// defectos de amnesia, los del workspace (Servicio.Defectos, que sale del
// `memoria:` de su yaml) y lo guardado en la base del workspace con
// GuardarConfig, que manda campo a campo. Un workspace sin nada usa los defectos.
func (s *Servicio) Config(ctx context.Context, workspace string) (domain.ConfigMemoria, error) {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.ConfigMemoria{}, err
	}
	v, ok, err := mem.Meta(ctx, ClaveConfig)
	if err != nil {
		return domain.ConfigMemoria{}, err
	}
	var guardada domain.ConfigMemoria
	if ok {
		if err := json.Unmarshal([]byte(v), &guardada); err != nil {
			return domain.ConfigMemoria{}, fmt.Errorf("la configuración de memoria de %s está dañada: %w", workspace, err)
		}
	}
	c := guardada.Sobre(s.defectos(workspace)).Normalizada()
	if err := c.Validar(); err != nil {
		return domain.ConfigMemoria{}, err
	}
	return c, nil
}

// defectos son los valores por defecto del workspace (los de su yaml), o nada.
func (s *Servicio) defectos(workspace string) domain.ConfigMemoria {
	if s.Defectos == nil {
		return domain.ConfigMemoria{}
	}
	return s.Defectos(workspace)
}

// GuardarConfig valida y guarda la configuración de memoria del workspace, y
// devuelve cómo queda (con los defectos aplicados). Se guardan solo los campos
// que la persona fijó: los que deja vacíos siguen los valores por defecto del
// workspace (su yaml), también si ese yaml cambia más tarde.
func (s *Servicio) GuardarConfig(ctx context.Context, workspace string, c domain.ConfigMemoria) (domain.ConfigMemoria, error) {
	efectiva := c.Sobre(s.defectos(workspace)).Normalizada()
	if err := efectiva.Validar(); err != nil {
		return domain.ConfigMemoria{}, err
	}
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return domain.ConfigMemoria{}, err
	}
	b, _ := json.Marshal(c)
	if err := mem.PonerMeta(ctx, ClaveConfig, string(b)); err != nil {
		return domain.ConfigMemoria{}, err
	}
	return efectiva, nil
}

// EntradaPaquete es lo que hace falta para armar el paquete de una sesión.
type EntradaPaquete struct {
	Workspace string
	// Sesion es el id de la sesión: su propio resumen no se le manda y, al
	// entregar el paquete, se anota lo enviado a su nombre. Vacío en una
	// previsualización de una sesión que aún no existe.
	Sesion string
	Repo   string
	Hilo   string
	// Tarjeta es el id de la tarjeta de la sesión, si cuelga de una.
	Tarjeta string
	// TextoTarjeta da la sección de la tarjeta recortada a tope caracteres (0 =
	// sin tope). nil = la sesión no tiene tarjeta. Lo arma la capa app, que es
	// la que conoce el tablero.
	TextoTarjeta func(tope int) string
}

// SeccionPaquete describe cómo quedó una sección del paquete.
type SeccionPaquete struct {
	Nombre string `json:"nombre"`
	Tope   int    `json:"tope"`  // caracteres que le tocaron
	Chars  int    `json:"chars"` // caracteres que ocupa (0 = no entró nada)
	Items  int    `json:"items"` // elementos incluidos
}

// Paquete es el contexto de arranque de una sesión.
type Paquete struct {
	Texto string `json:"texto"`
	// Presupuesto es memoria.paquete_chars; Chars, lo que ocupa Texto.
	Presupuesto int              `json:"presupuesto"`
	Chars       int              `json:"chars"`
	Secciones   []SeccionPaquete `json:"secciones"`
	// Observaciones son los ids de las observaciones que entraron en el texto.
	Observaciones []string `json:"observaciones"`
}

// elemento es una línea candidata de una sección.
type elemento struct {
	texto string
	obs   string // id de la observación (vacío si no es una)
}

// Paquete arma el paquete de la sesión descrita por in, sin anotar nada: sirve
// para previsualizar. EntregarPaquete es lo que se llama al abrir la sesión.
func (s *Servicio) Paquete(ctx context.Context, in EntradaPaquete) (Paquete, error) {
	cfg, err := s.Config(ctx, in.Workspace)
	if err != nil {
		return Paquete{}, err
	}
	mem, err := s.Almacenes.De(in.Workspace)
	if err != nil {
		return Paquete{}, err
	}
	conTarjeta := in.TextoTarjeta != nil
	pesos := domain.PesosPaquete()

	// Candidatos de cada sección, en el orden de domain.PesosPaquete.
	var (
		tarjetaTxt string
		listas     [5][]elemento
	)
	if conTarjeta {
		tarjetaTxt = strings.TrimRight(in.TextoTarjeta(0), "\n")
	}
	if listas[1], err = s.elementosConvenciones(ctx, mem, in); err != nil {
		return Paquete{}, err
	}
	if listas[2], err = s.elementosDecisiones(ctx, mem, in, conTarjeta); err != nil {
		return Paquete{}, err
	}
	if listas[3], err = s.elementosSesiones(ctx, mem, in); err != nil {
		return Paquete{}, err
	}
	if listas[4], err = s.elementosProblemas(ctx, mem, in, conTarjeta); err != nil {
		return Paquete{}, err
	}

	// La línea de commits va siempre y se descuenta primero; el resto se reparte.
	lineaCommits := domain.LineaModoCommits(cfg.Commits, in.Tarjeta) + "\n"
	disponible := cfg.PaqueteChars - utf8.RuneCountInString(lineaCommits)

	titulos := [5]string{"", "Convenciones vigentes", "Decisiones vigentes", "Últimas sesiones", "Problemas abiertos"}
	demandas := make([]int, len(pesos))
	pcts := make([]int, len(pesos))
	for i, p := range pesos {
		pcts[i] = p.Pct
	}
	if tarjetaTxt != "" {
		demandas[0] = utf8.RuneCountInString(tarjetaTxt) + 2 // el texto, su salto y la línea en blanco
	}
	for i := 1; i < len(pesos); i++ {
		_, _, n := acomodar(titulos[i], listas[i], 1<<30, i == 3)
		demandas[i] = n
	}
	topes := domain.Repartir(disponible, demandas, pcts)

	var (
		b   strings.Builder
		sec = make([]SeccionPaquete, 0, len(pesos))
		ids []string
	)
	for i, p := range pesos {
		sc := SeccionPaquete{Nombre: p.Nombre, Tope: topes[i]}
		var texto string
		if i == 0 {
			if tarjetaTxt != "" && topes[i] > 2 {
				texto = cortar(strings.TrimRight(in.TextoTarjeta(topes[i]-2), "\n"), topes[i]-2) + "\n\n"
				sc.Items = 1
			}
		} else {
			var usados []elemento
			texto, usados, _ = acomodar(titulos[i], listas[i], topes[i], i == 3)
			sc.Items = len(usados)
			for _, u := range usados {
				if u.obs != "" {
					ids = append(ids, u.obs)
				}
			}
		}
		sc.Chars = utf8.RuneCountInString(texto)
		b.WriteString(texto)
		sec = append(sec, sc)
	}
	b.WriteString(lineaCommits)

	texto := strings.TrimRight(b.String(), "\n")
	// Garantía final: las cuentas de arriba no deberían pasarse nunca; si por un
	// descuido lo hicieran, el tope del workspace manda.
	texto = cortar(texto, cfg.PaqueteChars)
	return Paquete{
		Texto: texto, Presupuesto: cfg.PaqueteChars, Chars: utf8.RuneCountInString(texto),
		Secciones: sec, Observaciones: ids,
	}, nil
}

// EntregarPaquete arma el paquete y anota en «enviadas» las observaciones que
// llevan, para que el contexto por mensaje no las repita en esta sesión. Si no
// se pudo anotar, devuelve igualmente el paquete (lo importante es entregarlo)
// junto al error.
func (s *Servicio) EntregarPaquete(ctx context.Context, in EntradaPaquete) (Paquete, error) {
	p, err := s.Paquete(ctx, in)
	if err != nil || in.Sesion == "" {
		return p, err
	}
	mem, err := s.Almacenes.De(in.Workspace)
	if err != nil {
		return p, err
	}
	if err := mem.MarcarEnviadas(ctx, in.Sesion, p.Observaciones); err != nil {
		return p, err
	}
	return p, nil
}

// ---- Candidatos de cada sección ----

func (s *Servicio) vigentes(ctx context.Context, mem *memstore.Store, in EntradaPaquete, c memstore.Consulta) ([]domain.Observacion, error) {
	c.Workspace = in.Workspace
	c.Estados = []domain.EstadoObs{domain.ObsVigente}
	c.Limite = candidatosPaq
	rs, err := mem.Buscar(ctx, c)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Observacion, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Observacion)
	}
	return out, nil
}

// reposDelPaquete son los repos cuyas observaciones aplican a la sesión, con el
// mismo criterio en todas las secciones: una sesión de un repo recibe lo de ese
// repo y lo que vale para todo el workspace (sin repo); una sesión sin repo
// recibe solo lo que vale para todo el workspace, porque lo de cada repo no le
// concierne. (Las sesiones previas siguen la misma regla pero sin el «todo el
// workspace»: ver elementosSesiones.)
func reposDelPaquete(repo string) []string {
	if repo == "" {
		return []string{""}
	}
	return []string{repo, ""}
}

// elementosConvenciones: las convenciones vigentes del repo (y las del
// workspace entero); ver reposDelPaquete.
func (s *Servicio) elementosConvenciones(ctx context.Context, mem *memstore.Store, in EntradaPaquete) ([]elemento, error) {
	obs, err := s.vigentes(ctx, mem, in, memstore.Consulta{Tipos: []domain.TipoObs{domain.ObsConvencion}, Repos: reposDelPaquete(in.Repo)})
	if err != nil {
		return nil, err
	}
	out := make([]elemento, 0, len(obs))
	for _, o := range obs {
		out = append(out, elemento{texto: conTema(o.Tema, textoDe(o)), obs: o.ID})
	}
	return out, nil
}

// elementosDecisiones: las decisiones vigentes del hilo si lo hay (y tiene
// decisiones); si no, las del repo. Más recientes primero. Con tarjeta se omiten
// las de la propia tarjeta: ya están en su sección. Si el hilo se creó solo para
// la sesión y nadie más está en él (hiloAutoSoloDe), no acota nada: se suman las
// del repo, como si la sesión no tuviera hilo.
func (s *Servicio) elementosDecisiones(ctx context.Context, mem *memstore.Store, in EntradaPaquete, conTarjeta bool) ([]elemento, error) {
	tipos := []domain.TipoObs{domain.ObsDecision}
	var obs []domain.Observacion
	var err error
	if in.Hilo != "" {
		if obs, err = s.vigentes(ctx, mem, in, memstore.Consulta{Tipos: tipos, Hilo: in.Hilo}); err != nil {
			return nil, err
		}
		obs = sinTarjeta(obs, in.Tarjeta, conTarjeta)
	}
	if len(obs) == 0 || s.hiloAutoSoloDe(ctx, mem, in) {
		delRepo, err := s.vigentes(ctx, mem, in, memstore.Consulta{Tipos: tipos, Repos: reposDelPaquete(in.Repo)})
		if err != nil {
			return nil, err
		}
		obs = sumarObs(obs, sinTarjeta(delRepo, in.Tarjeta, conTarjeta))
	}
	out := make([]elemento, 0, len(obs))
	for _, o := range obs {
		linea := o.Titulo
		if o.Texto != "" {
			linea += ". Por qué: " + o.Texto
		}
		out = append(out, elemento{texto: conTema(o.Tema, linea), obs: o.ID})
	}
	return out, nil
}

// elementosSesiones: los resúmenes de las últimas sesiones del hilo (o del
// repo si no hay hilo o el hilo aún no tiene resúmenes), sin la propia sesión.
// Es historial de un repo: una sesión de un repo recibe solo las de ese repo, y
// una sin repo solo las de sesiones sin repo (no las de todos los repos). Si el
// hilo se creó solo para la sesión y nadie más está en él, se suman los del repo.
func (s *Servicio) elementosSesiones(ctx context.Context, mem *memstore.Store, in EntradaPaquete) ([]elemento, error) {
	tipos := []domain.TipoObs{domain.ObsResumenSesion}
	var obs []domain.Observacion
	var err error
	if in.Hilo != "" {
		if obs, err = s.vigentes(ctx, mem, in, memstore.Consulta{Tipos: tipos, Hilo: in.Hilo}); err != nil {
			return nil, err
		}
		obs = sinSesion(obs, in.Sesion)
	}
	if len(obs) == 0 || s.hiloAutoSoloDe(ctx, mem, in) {
		delRepo, err := s.vigentes(ctx, mem, in, memstore.Consulta{Tipos: tipos, Repos: []string{in.Repo}})
		if err != nil {
			return nil, err
		}
		obs = sumarObs(obs, sinSesion(delRepo, in.Sesion))
	}
	if len(obs) > maxSesionesPaq {
		obs = obs[:maxSesionesPaq]
	}
	out := make([]elemento, 0, len(obs))
	for _, o := range obs {
		linea := o.TS.UTC().Format("2006-01-02") + " · "
		if o.Tarjeta != "" {
			linea += o.Tarjeta + " · "
		}
		out = append(out, elemento{texto: linea + textoDe(o), obs: o.ID})
	}
	return out, nil
}

// elementosProblemas: los problemas abiertos (vigentes) del repo y del
// workspace entero, sin los de la propia tarjeta.
func (s *Servicio) elementosProblemas(ctx context.Context, mem *memstore.Store, in EntradaPaquete, conTarjeta bool) ([]elemento, error) {
	obs, err := s.vigentes(ctx, mem, in, memstore.Consulta{Tipos: []domain.TipoObs{domain.ObsProblema}, Repos: reposDelPaquete(in.Repo)})
	if err != nil {
		return nil, err
	}
	obs = sinTarjeta(obs, in.Tarjeta, conTarjeta)
	out := make([]elemento, 0, len(obs))
	for _, o := range obs {
		out = append(out, elemento{texto: textoDe(o) + " (" + o.TS.UTC().Format("2006-01-02") + ")", obs: o.ID})
	}
	return out, nil
}

// hiloAutoSoloDe dice si el hilo del paquete se creó solo para la sesión y nadie
// más está en él: un hilo así nace vacío y no dice nada del trabajo del repo, de
// modo que no debe esconder lo que el repo ya tiene guardado.
func (s *Servicio) hiloAutoSoloDe(ctx context.Context, mem *memstore.Store, in EntradaPaquete) bool {
	if in.Hilo == "" || in.Sesion == "" {
		return false
	}
	se, err := mem.Sesion(ctx, in.Sesion)
	return err == nil && se.Hilo == in.Hilo && hiloAutoSolo(ctx, mem, se)
}

// sumarObs deja las de base y añade las de extra que no estén ya (por id).
func sumarObs(base, extra []domain.Observacion) []domain.Observacion {
	vistas := make(map[string]bool, len(base))
	for _, o := range base {
		vistas[o.ID] = true
	}
	for _, o := range extra {
		if !vistas[o.ID] {
			base = append(base, o)
		}
	}
	return base
}

func sinTarjeta(obs []domain.Observacion, tarjeta string, activo bool) []domain.Observacion {
	if !activo || tarjeta == "" {
		return obs
	}
	out := obs[:0:0]
	for _, o := range obs {
		if o.Tarjeta != tarjeta {
			out = append(out, o)
		}
	}
	return out
}

func sinSesion(obs []domain.Observacion, sesion string) []domain.Observacion {
	if sesion == "" {
		return obs
	}
	out := obs[:0:0]
	for _, o := range obs {
		if o.Sesion != sesion {
			out = append(out, o)
		}
	}
	return out
}

// textoDe es el cuerpo de una observación: su texto, o el título si no tiene.
func textoDe(o domain.Observacion) string {
	if o.Texto != "" {
		return o.Texto
	}
	return o.Titulo
}

func conTema(tema, linea string) string {
	if tema == "" {
		return linea
	}
	return "[" + tema + "] " + linea
}

// ---- Acomodar una sección en su tope ----

// acomodar da forma de sección («## Título» y una viñeta por elemento, seguida
// de una línea en blanco) con los elementos que caben en tope caracteres, en el
// orden dado. Devuelve el texto, los elementos incluidos y cuánto ocuparía la
// sección completa (lo que pide, para repartir el presupuesto). Sin elementos,
// o si ni uno cabe, el texto es vacío. Con equitativo, cada elemento recibe una
// parte igual del espacio (los cortos devuelven lo que les sobra): para
// resúmenes largos, de modo que uno solo no desplace a los demás.
func acomodar(titulo string, items []elemento, tope int, equitativo bool) (texto string, usados []elemento, demanda int) {
	if len(items) == 0 {
		return "", nil, 0
	}
	cab := "## " + titulo + "\n"
	cabN := utf8.RuneCountInString(cab)
	const fin = 1 // la línea en blanco que separa secciones

	maxLinea := maxLineaPaquete
	if equitativo {
		maxLinea = maxLineaSesion
	}
	lineas := make([]string, len(items))
	for i, it := range items {
		lineas[i] = "- " + cortar(enUnaLinea(it.texto), maxLinea)
	}
	demanda = cabN + fin
	for _, l := range lineas {
		demanda += utf8.RuneCountInString(l) + 1
	}
	if tope >= demanda {
		tope = demanda
	}

	if equitativo {
		libres := tope - cabN - fin
		demandas := make([]int, len(lineas))
		pesos := make([]int, len(lineas))
		for i, l := range lineas {
			demandas[i], pesos[i] = utf8.RuneCountInString(l)+1, 1
		}
		partes := domain.Repartir(libres, demandas, pesos)
		for i := range lineas {
			if partes[i] >= minItemPaquete {
				lineas[i] = cortar(lineas[i], partes[i]-1)
			} else {
				lineas[i] = ""
			}
		}
	}

	var b strings.Builder
	b.WriteString(cab)
	usado := cabN + fin
	for i, l := range lineas {
		if l == "" {
			continue
		}
		n := utf8.RuneCountInString(l) + 1
		if usado+n > tope {
			if len(usados) == 0 && tope-usado >= minItemPaquete {
				l = cortar(l, tope-usado-1)
				n = utf8.RuneCountInString(l) + 1
			} else {
				break
			}
		}
		b.WriteString(l + "\n")
		usado += n
		usados = append(usados, items[i])
	}
	if len(usados) == 0 {
		return "", nil, demanda
	}
	b.WriteString("\n")
	return b.String(), usados, demanda
}

// cortar deja s en a lo más max caracteres, marcando el corte con «…».
func cortar(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:max-1]), " \t\n") + "…"
}
