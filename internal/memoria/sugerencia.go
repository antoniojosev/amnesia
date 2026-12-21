package memoria

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/antoniojosev/amnesia/internal/adapters/memstore"
	"github.com/antoniojosev/amnesia/internal/domain"
)

// Contexto por mensaje: con cada mensaje de la persona (UserPromptSubmit) se
// busca en la memoria, sin modelo, lo que se sabe de lo que pregunta, y solo si
// la coincidencia es fuerte se agregan unas pocas líneas al contexto del
// agente. Nunca bloquea: si la búsqueda no termina en PlazoSugerencia, no se
// manda nada.

// PlazoSugerencia es el tiempo máximo de una sugerencia, lectura y escritura incluidas.
const PlazoSugerencia = 50 * time.Millisecond

// ClaveRangosRecientes es la clave de meta con los rank de las últimas
// consultas del workspace (el del mejor resultado de cada una, en el orden en que
// se hicieron, separados por comas): de ahí sale la vara con la que se mide qué
// es una coincidencia fuerte (ver varaDe).
//
// §6 pide medir contra «el mejor resultado histórico». Un mínimo absoluto es un
// trinquete: basta una consulta con un identificador o una palabra rara que
// acierte muy fuerte para dejar una vara que las preguntas normales ya no
// alcanzan nunca en ese workspace. Por eso (1) cada rank se normaliza por los
// términos que de verdad aciertan en ese resultado, no por los del mensaje, y
// (2) la vara es la mediana de una ventana de las últimas consultas, que un
// valor extremo no mueve. El nombre de la clave cambió para no heredar varas viejas.
const ClaveRangosRecientes = "rank_por_acierto_recientes"

// ventanaVara es cuántas consultas recientes entran en la vara.
const ventanaVara = 32

const (
	maxLineaSugerencia = 160
	maxTerminos        = 16
	candidatosSug      = 30
)

// reglasModo son los parámetros de cada modo de contexto por mensaje (§6).
type reglasModo struct {
	lineas int
	// umbral: una observación pasa si su rank por acierto ≤ umbral × la vara del
	// workspace (los rank son negativos: más negativo = más relevante, así que un
	// factor MENOR es más laxo: con vara -10, 0,6 pide ≤ -6 y 0,4 pide ≤ -4).
	umbral float64
	// exigeTituloTema: al menos un término de la consulta debe acertar en el
	// tema o el título de la observación, no solo en su texto.
	exigeTituloTema bool
	// exigeCobertura: la observación debe acertar al menos aciertosMinimos de los
	// tokens de la consulta, para que una sola palabra incidental no baste.
	exigeCobertura bool
}

// aciertosMinimos es la cobertura que pide el modo conservador para una consulta
// de n tokens: 2 aciertos, o uno solo si la consulta tiene a lo más dos tokens.
func aciertosMinimos(n int) int {
	return min(2, (n+1)/2)
}

// Parámetros de los modos. «apagado» no consulta.
var (
	reglasConservador = reglasModo{lineas: 3, umbral: 0.6, exigeTituloTema: true, exigeCobertura: true}
	reglasAmplio      = reglasModo{lineas: 6, umbral: 0.4}
)

// Sugerida es lo que se va a mandar al agente por un mensaje y los ids de las
// observaciones que lo componen, que ya quedaron anotadas como enviadas.
type Sugerida struct {
	Texto string
	IDs   []string
}

// Sugerencia devuelve las líneas de memoria relacionadas con el mensaje de la
// persona, o "" si no hay coincidencia fuerte, si el modo es «apagado», o si no
// dio tiempo. Excluye lo que la sesión ya recibió (el paquete y sugerencias
// anteriores) y anota lo que devuelve como enviado. repo es el de la sesión:
// sus observaciones (y las de todo el workspace) van antes que las de otros repos.
func (s *Servicio) Sugerencia(ctx context.Context, workspace, sesion, repo, prompt string) (string, error) {
	sg, err := s.Sugerir(ctx, workspace, sesion, repo, prompt)
	return sg.Texto, err
}

// Sugerir es Sugerencia con los ids a la vista: quien llama que no llegue a
// entregar el texto (porque abandonó la espera) debe deshacer la anotación con
// DeshacerSugerencia, para que «anotado» siga implicando «entregado».
func (s *Servicio) Sugerir(ctx context.Context, workspace, sesion, repo, prompt string) (Sugerida, error) {
	plazo := s.PlazoSugerencia
	if plazo <= 0 {
		plazo = PlazoSugerencia
	}
	ctx, cancelar := context.WithTimeout(ctx, plazo)
	defer cancelar()

	terminos := TerminosDePrompt(prompt)
	if len(terminos) == 0 {
		return Sugerida{}, nil
	}
	tokens := memstore.TokensConsulta(strings.Join(terminos, " "))
	cfg, err := s.Config(ctx, workspace)
	if err != nil {
		return Sugerida{}, finPorPlazo(err)
	}
	var reglas reglasModo
	switch cfg.PorMensaje {
	case domain.MensajeConservador:
		reglas = reglasConservador
	case domain.MensajeAmplio:
		reglas = reglasAmplio
	default: // apagado
		return Sugerida{}, nil
	}

	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return Sugerida{}, finPorPlazo(err)
	}
	rs, err := mem.Buscar(ctx, memstore.Consulta{
		Workspace: workspace, Q: strings.Join(terminos, " "), Cualquiera: true,
		Estados: []domain.EstadoObs{domain.ObsVigente}, Limite: candidatosSug,
	})
	if err != nil {
		return Sugerida{}, finPorPlazo(err)
	}
	if len(rs) == 0 {
		return Sugerida{}, nil
	}
	// Los rank se comparan por término que acierta: un resultado que acierta 3
	// términos y otro que acierta 1 quedan en la misma escala, y las palabras de
	// relleno del mensaje (que no aciertan nada) ya no diluyen nada.
	vara, err := s.actualizarVara(ctx, mem, mejorPorAcierto(tokens, rs))
	if err != nil {
		return Sugerida{}, finPorPlazo(err)
	}
	enviadas, err := mem.Enviadas(ctx, sesion)
	if err != nil {
		return Sugerida{}, finPorPlazo(err)
	}

	// Cada candidato dice si pasaría en conservador: «amplio» es siempre un
	// superconjunto de «conservador» (umbral más laxo, sin exigir título/tema ni
	// cobertura), y con tope de líneas lo de conservador va primero, de modo que
	// nunca queda fuera de lo que devuelve amplio.
	type candidato struct {
		r             memstore.Resultado
		enConservador bool
	}
	var fuertes []candidato
	for _, r := range rs {
		if enviadas[r.Observacion.ID] {
			continue
		}
		n := aciertos(tokens, r.Observacion)
		rank := rankPorAcierto(tokens, r)
		pasa := func(rg reglasModo) bool {
			return esFuerte(rank, vara, rg.umbral) &&
				(!rg.exigeTituloTema || aciertaTituloOTema(terminos, r.Observacion)) &&
				(!rg.exigeCobertura || n >= aciertosMinimos(len(tokens)))
		}
		if !pasa(reglas) {
			continue
		}
		fuertes = append(fuertes, candidato{r: r, enConservador: reglas == reglasConservador || pasa(reglasConservador)})
	}
	// Primero lo que pasaría en conservador, luego el repo de la sesión y lo de
	// todo el workspace; dentro de cada grupo se conserva el orden de relevancia.
	sort.SliceStable(fuertes, func(i, j int) bool {
		if fuertes[i].enConservador != fuertes[j].enConservador {
			return fuertes[i].enConservador
		}
		return aplicaARepo(fuertes[i].r.Observacion, repo) && !aplicaARepo(fuertes[j].r.Observacion, repo)
	})
	if len(fuertes) > reglas.lineas {
		fuertes = fuertes[:reglas.lineas]
	}
	if len(fuertes) == 0 {
		return Sugerida{}, nil
	}

	lineas := make([]string, 0, len(fuertes))
	ids := make([]string, 0, len(fuertes))
	for _, c := range fuertes {
		lineas = append(lineas, LineaSugerencia(c.r.Observacion))
		ids = append(ids, c.r.Observacion.ID)
	}
	// «Anotado» siempre implica «entregado»: se decide primero si hay tiempo, se
	// anota como último paso, y si el plazo vence justo después de anotar se
	// deshace la anotación (la transacción ya había confirmado) y no se manda nada.
	if ctx.Err() != nil {
		return Sugerida{}, nil
	}
	if err := mem.MarcarEnviadas(ctx, sesion, ids); err != nil {
		return Sugerida{}, finPorPlazo(err)
	}
	if s.trasAnotarEnviadas != nil {
		s.trasAnotarEnviadas()
	}
	if ctx.Err() != nil {
		if err := s.DeshacerSugerencia(workspace, sesion, ids); err != nil {
			return Sugerida{}, err
		}
		return Sugerida{}, nil
	}
	return Sugerida{Texto: strings.Join(lineas, "\n"), IDs: ids}, nil
}

// DeshacerSugerencia quita de lo enviado a la sesión las observaciones de una
// sugerencia que no llegó a entregarse. Tiene su propio plazo: se usa justo
// cuando el de la sugerencia ya venció.
func (s *Servicio) DeshacerSugerencia(workspace, sesion string, ids []string) error {
	mem, err := s.Almacenes.De(workspace)
	if err != nil {
		return err
	}
	ctx, cancelar := context.WithTimeout(context.Background(), plazoDeshacer)
	defer cancelar()
	return mem.DesmarcarEnviadas(ctx, sesion, ids)
}

// plazoDeshacer acota la limpieza de lo anotado cuando el plazo de la sugerencia
// venció justo después de anotarlo.
const plazoDeshacer = 500 * time.Millisecond

// finPorPlazo convierte «se acabó el tiempo» en «no hay sugerencia», sin error.
func finPorPlazo(err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

// esFuerte dice si un rank alcanza el umbral respecto de la vara. Ambos son
// negativos: más negativo es más relevante, así que «fuerte» es rank ≤
// umbral × vara.
func esFuerte(rank, vara, umbral float64) bool {
	return rank <= umbral*vara
}

// rankPorAcierto es el rank de un resultado por término que acierta: un
// resultado que acierta 3 términos y otro que acierta 1 quedan en la misma
// escala, y las palabras de relleno del mensaje (que no aciertan nada) no
// diluyen nada.
func rankPorAcierto(tokens []memstore.TokenConsulta, r memstore.Resultado) float64 {
	return r.Rank / float64(max(1, aciertos(tokens, r.Observacion)))
}

// mejorPorAcierto es el rank por acierto más relevante (el más negativo) de los
// resultados. No es el del primero: el orden de la búsqueda es el del rank
// crudo, y por acierto puede ganar otro. rs no puede estar vacío.
func mejorPorAcierto(tokens []memstore.TokenConsulta, rs []memstore.Resultado) float64 {
	mejor := rankPorAcierto(tokens, rs[0])
	for _, r := range rs[1:] {
		mejor = min(mejor, rankPorAcierto(tokens, r))
	}
	return mejor
}

// actualizarVara anota el rank por acierto del mejor resultado de esta consulta
// en la ventana de las recientes y devuelve la vara resultante.
//
// Leer, modificar y escribir la meta va en una sola transacción de escritura
// (Store.ActualizarMeta): dos mensajes simultáneos del mismo workspace se
// serializan y ninguno pierde su entrada de la ventana.
func (s *Servicio) actualizarVara(ctx context.Context, mem *memstore.Store, rank float64) (float64, error) {
	var rangos []float64
	_, err := mem.ActualizarMeta(ctx, ClaveRangosRecientes, func(v string) (string, error) {
		rangos = rangos[:0]
		for _, p := range strings.Split(v, ",") {
			if f, err := strconv.ParseFloat(strings.TrimSpace(p), 64); err == nil && f < 0 {
				rangos = append(rangos, f)
			}
		}
		rangos = append(rangos, rank)
		if len(rangos) > ventanaVara {
			rangos = rangos[len(rangos)-ventanaVara:]
		}
		partes := make([]string, len(rangos))
		for i, f := range rangos {
			partes[i] = strconv.FormatFloat(f, 'g', 6, 64)
		}
		return strings.Join(partes, ","), nil
	})
	if err != nil {
		return 0, err
	}
	return varaDe(rangos), nil
}

// varaDe es la vara de «coincidencia fuerte»: la mediana de los rank recientes
// (con un número par, el punto medio de los dos centrales). Negativa, como ellos.
func varaDe(rangos []float64) float64 {
	if len(rangos) == 0 {
		return 0
	}
	o := append([]float64(nil), rangos...)
	sort.Float64s(o)
	n := len(o)
	if n%2 == 1 {
		return o[n/2]
	}
	return (o[n/2-1] + o[n/2]) / 2
}

// aciertos cuenta los tokens de la consulta que aciertan en la observación
// (título, texto o tema), con el mismo criterio que la búsqueda: por palabra
// entera o por prefijo de la raíz, sin acentos.
func aciertos(tokens []memstore.TokenConsulta, o domain.Observacion) int {
	return len(tokensAcertados(tokens, o.Titulo+" "+o.Texto+" "+o.Tema))
}

// tokensAcertados devuelve cuáles de los tokens (por su palabra) aciertan en el
// texto, con el criterio de aciertos.
func tokensAcertados(tokens []memstore.TokenConsulta, texto string) map[string]bool {
	palabras := partirPalabras(sinAcentos(texto))
	out := map[string]bool{}
	for _, t := range tokens {
		p, raiz := sinAcentos(t.Palabra), sinAcentos(t.Raiz)
		for _, w := range palabras {
			if w == p || (t.Prefijo && strings.HasPrefix(w, raiz)) {
				out[t.Palabra] = true
				break
			}
		}
	}
	return out
}

func aplicaARepo(o domain.Observacion, repo string) bool {
	return o.Repo == "" || o.Repo == repo
}

// LineaSugerencia da forma de línea a una observación: «tipo · título — texto
// recortado», en una sola línea y de a lo más 160 caracteres.
func LineaSugerencia(o domain.Observacion) string {
	titulo := enUnaLinea(o.Titulo)
	texto := enUnaLinea(o.Texto)
	cuerpo := titulo
	if texto != "" {
		// El título suele ser el comienzo del texto: no se repite.
		if base := strings.TrimSuffix(titulo, "…"); strings.HasPrefix(texto, base) {
			cuerpo = texto
		} else {
			cuerpo = titulo + " — " + texto
		}
	}
	return cortar(string(o.Tipo)+" · "+cuerpo, maxLineaSugerencia)
}

// ---- Términos del mensaje ----

// TerminosDePrompt saca de un mensaje los términos que valen la pena buscar: las
// palabras de 4 letras o más que no sean de parada y los identificadores con
// guion, punto, barra o guion bajo (rutas, «pagos/webhook», «api.go»), enteros.
// Sin repetidos, en minúsculas y como mucho maxTerminos, en el orden en que aparecen.
func TerminosDePrompt(prompt string) []string {
	var out []string
	vistos := map[string]bool{}
	for _, crudo := range strings.Fields(strings.ToLower(prompt)) {
		if strings.Contains(crudo, "://") { // una URL no es un término de búsqueda
			continue
		}
		t := strings.TrimFunc(crudo, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		if t == "" {
			continue
		}
		var nuevo string
		if esIdentificador(t) {
			nuevo = t
		} else if utf8.RuneCountInString(t) >= 4 && !esDeParada(t) && !soloDigitos(t) {
			nuevo = t
		}
		if nuevo != "" && !vistos[nuevo] {
			vistos[nuevo] = true
			out = append(out, nuevo)
			if len(out) == maxTerminos {
				break
			}
		}
	}
	return out
}

// esIdentificador: letras o dígitos unidos por «-», «.», «/» o «_», con al
// menos dos trozos y cuatro letras en total («pagos/webhook», «api.go»). Una
// URL o un número con decimales no cuentan.
func esIdentificador(t string) bool {
	if strings.Contains(t, "://") {
		return false
	}
	trozos := strings.FieldsFunc(t, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(trozos) < 2 {
		return false
	}
	letras := 0
	for _, r := range t {
		if unicode.IsLetter(r) {
			letras++
		}
	}
	return letras >= 4 && strings.ContainsAny(t, "-./_")
}

func soloDigitos(t string) bool {
	for _, r := range t {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

var plegadoAcentos = strings.NewReplacer(
	"á", "a", "à", "a", "ä", "a", "â", "a", "é", "e", "è", "e", "ë", "e", "ê", "e",
	"í", "i", "ì", "i", "ï", "i", "î", "i", "ó", "o", "ò", "o", "ö", "o", "ô", "o",
	"ú", "u", "ù", "u", "ü", "u", "û", "u", "ñ", "n",
)

func sinAcentos(s string) string { return plegadoAcentos.Replace(strings.ToLower(s)) }

// paradas son palabras de 4 letras o más sin contenido propio (español e
// inglés), sin acentos.
var paradas = func() map[string]bool {
	m := map[string]bool{}
	for _, p := range strings.Fields(`
		para pero como este esta esto estos estas ese esa eso esos esas aquel aquella donde cuando quien quienes cual cuales
		cuanto cuantos hacer hace hacen hacemos haces puedes puede pueden podrias podria podemos quiero quieres quiere
		necesito necesitas necesita favor porque entre sobre desde hasta tiene tienen tengo tienes tenemos todo todos toda
		todas algo alguna algun alguno algunos otro otra otros otras mismo misma ahora luego entonces tambien aunque sino
		segun cada aqui alli vamos vale bien bueno buena gracias hola debe deben deberia sera seria estar estoy esta estan
		estamos habia hemos haya esta sido siendo ser son eres soy fuera dentro antes despues mientras durante menos mucho
		mucha muchos muchas poco poca pocos pocas nada nunca siempre quiza cosa cosas lado vez veces digo dime dame mira
		ver veo vea ejemplo haga hagas hagan hagamos tengas tenga puedas pueda quieras quiera sepas sabes sabe
		digas diga dijo dices dice hecho hecha estes este esten
		this that with have from what when where which would could should there their about please thanks just also like
		into them then than been does make want need will your they were here some more
	`) {
		m[p] = true
	}
	return m
}()

func esDeParada(t string) bool { return paradas[sinAcentos(t)] }

// ---- Acierto en título o tema ----

// aciertaTituloOTema dice si algún término de la consulta aparece (como
// palabra o como comienzo de palabra, ignorando acentos y plurales simples) en
// el título o el tema de la observación.
func aciertaTituloOTema(terminos []string, o domain.Observacion) bool {
	palabras := partirPalabras(sinAcentos(o.Titulo + " " + o.Tema))
	for _, t := range terminos {
		for _, p := range partirPalabras(sinAcentos(t)) {
			if utf8.RuneCountInString(p) < 3 {
				continue
			}
			raiz := raizPlural(p)
			for _, w := range palabras {
				if w == p || strings.HasPrefix(w, raiz) {
					return true
				}
			}
		}
	}
	return false
}

func partirPalabras(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// raizPlural quita un plural simple del español («decisiones» → «decision»,
// «ramas» → «rama»), igual que la consulta de búsqueda.
func raizPlural(p string) string {
	r := []rune(p)
	n := len(r)
	switch {
	case n > 5 && strings.HasSuffix(p, "es"):
		return string(r[:n-2])
	case n > 3 && strings.HasSuffix(p, "s"):
		return string(r[:n-1])
	}
	return p
}
