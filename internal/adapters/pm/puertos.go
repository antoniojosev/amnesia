package pm

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/antoniojosev/pm/client"

	"github.com/antoniojosev/amnesia/internal/entorno/contratos"
	puertosentorno "github.com/antoniojosev/amnesia/internal/entorno/puertos"
)

var _ contratos.Puertos = (*Puertos)(nil)

// intentosPorPuerto acota cuántas veces se vuelve a pedir un puerto a la
// implementación propia cuando pm ya lo tiene en otro arriendo.
const intentosPorPuerto = 4

// Soltador es lo opcional que Puertos usa de la implementación propia para
// devolver un puerto concreto (puertos.Propio lo cumple).
type Soltador interface {
	Soltar(dueño string, puertos ...int)
}

// Puertos es contratos.Puertos con pm: refleja las reservas de la
// implementación propia como arriendos de pm y sus nombres como rutas
// explícitas (pm-12), para que `pm ls` y otras herramientas respeten los
// puertos de los entornos y el nombre <slug>.localhost llegue también por
// Caddy.
//
// La implementación propia sigue siendo la autoridad: elige el puerto (con la
// exclusión compartida con las reservas por tarjeta, los rangos por workspace y
// la comprobación por bind), valida que el nombre y el puerto son del entorno y
// alimenta el proxy del daemon. pm es un espejo que además puede objetar un
// puerto: si ya lo tiene en un arriendo de otro, se pide otro. Si pm no
// responde, las reservas propias valen igual y no hay error.
type Puertos struct {
	// Cliente habla con el daemon de pm. Obligatorio.
	Cliente *client.Client
	// Propio es la implementación propia. Obligatoria: sin ella no hay proxy.
	Propio contratos.Puertos
	// Log recibe los avisos de lo que pm no pudo reflejar (nil = slog.Default).
	Log *slog.Logger

	mu         sync.Mutex
	dueños     map[string]string // slug del entorno → dueño de amnesia, de lo reservado aquí
	publicadas map[string]int    // host → puerto de las rutas que este adaptador puso en pm
}

func (p *Puertos) log() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// Reservar pide a la implementación propia n puertos y los refleja en pm, un
// arriendo por puerto para poder fijarlo (pm solo acepta un puerto de partida).
func (p *Puertos) Reservar(ctx context.Context, dueño string, n, preferido int) ([]int, error) {
	if p.Cliente == nil || p.Propio == nil {
		return nil, ErrSinCliente
	}
	owner := DueñoPM(dueño)
	var (
		buenos   []int
		arriendo []string // ids de los arriendos creados en esta llamada
		sinPM    bool     // pm dejó de responder: lo que falta se reserva sin espejo
	)
	// Los puertos que pm objetó siguen reservados en la propia mientras dura la
	// llamada, para que no los vuelva a elegir; al salir se sueltan todos.
	var descartados []int
	soltar := func(ps ...int) {
		if s, ok := p.Propio.(Soltador); ok {
			s.Soltar(dueño, ps...)
		}
	}
	defer func() { soltar(descartados...) }()
	deshacer := func() {
		p.soltarArriendos(ctx, arriendo)
		soltar(buenos...)
	}
	pref := preferido
	for intento := 0; len(buenos) < n && intento < intentosPorPuerto*n; intento++ {
		ps, err := p.Propio.Reservar(ctx, dueño, n-len(buenos), pref)
		pref = 0
		if err != nil {
			deshacer()
			return nil, err
		}
		for _, c := range ps {
			if sinPM {
				buenos = append(buenos, c)
				continue
			}
			l, err := p.Cliente.Leases.Create(ctx, client.LeaseRequest{Owner: owner, Count: 1, Prefer: c})
			if err != nil {
				p.log().Warn("pm no reflejó el arriendo de puertos; se sigue con la reserva propia", "dueno", dueño, "error", err)
				sinPM = true
				buenos = append(buenos, c)
				continue
			}
			if len(l.Ports) == 1 && l.Ports[0] == c {
				arriendo = append(arriendo, l.ID)
				buenos = append(buenos, c)
				continue
			}
			// pm tiene c ocupado (otro arriendo suyo): no es nuestro. Se suelta
			// el arriendo que nos dio y se pide otro puerto a la propia.
			p.soltarArriendos(ctx, []string{l.ID})
			descartados = append(descartados, c)
		}
	}
	if len(buenos) < n {
		deshacer()
		return nil, puertosentorno.ErrSinPuertos
	}
	// Solo con la reserva hecha: un intento fallido no deja el slug asociado.
	p.recordarDueño(dueño)
	return slices.Clone(buenos), nil
}

// Liberar suelta las reservas propias, los arriendos del dueño en pm y las
// rutas explícitas que pm tenía a su nombre. Lo que pm no pueda hacer no impide
// liberar lo propio.
func (p *Puertos) Liberar(ctx context.Context, dueño string) error {
	if p.Propio == nil {
		return ErrSinCliente
	}
	err := p.Propio.Liberar(ctx, dueño)
	if p.Cliente == nil {
		return err
	}
	owner := DueñoPM(dueño)
	host := puertosentorno.SlugDe(dueño) + ".localhost"
	// Lo que este adaptador publicó, antes de que olvidarDueño lo borre: sirve
	// para reconocer como propia una ruta sin dueño.
	puertoPublicado, hayPublicada := p.puertoPublicado(host)
	p.olvidarDueño(dueño)
	var puertosDelDueño []int
	if ls, e := p.Cliente.Leases.List(ctx, owner); e != nil {
		p.log().Warn("pm no listó los arriendos del dueño", "dueno", dueño, "error", e)
	} else {
		ids := make([]string, 0, len(ls))
		for _, l := range ls {
			ids = append(ids, l.ID)
			puertosDelDueño = append(puertosDelDueño, l.Ports...)
		}
		p.soltarArriendos(ctx, ids)
	}
	rs, e := p.Cliente.Routes.List(ctx)
	switch {
	case esNoExiste(e):
		// pm sin rutas explícitas: no hay nada que quitar.
	case e != nil:
		p.log().Warn("pm no listó las rutas", "error", e)
	default:
		for _, r := range rs {
			if r.Source != client.RouteExplicit {
				continue
			}
			// Las del dueño y la del nombre de su entorno cuando se publicó sin
			// dueño conocido (un puerto observado, sin reserva). Una ruta sin
			// dueño solo es de amnesia si la puso este adaptador o apunta a un
			// puerto del dueño: igual que Publicar, no se toca la que alguien
			// creó a mano para ese nombre. Una ruta de otro dueño tampoco.
			propia := r.Owner == "" && strings.EqualFold(r.Host, host) &&
				(hayPublicada && r.Port == puertoPublicado || slices.Contains(puertosDelDueño, r.Port))
			if strings.EqualFold(r.Owner, owner) || propia {
				p.quitarRuta(ctx, r.Host)
			}
		}
	}
	return err
}

// Publicar hace que host llegue al puerto por el proxy del daemon (la
// implementación propia, que valida que el puerto es del entorno) y, además,
// por Caddy con una ruta explícita de pm a nombre del dueño del puerto. Si pm
// no puede, el nombre sigue funcionando por el daemon.
func (p *Puertos) Publicar(ctx context.Context, host string, puerto int) error {
	if p.Propio == nil {
		return ErrSinCliente
	}
	if err := p.Propio.Publicar(ctx, host, puerto); err != nil {
		return err
	}
	if p.Cliente == nil {
		return nil
	}
	slug, ok := puertosentorno.SlugDeHost(host)
	if !ok { // Propio ya lo validó; defensa por si otra implementación no
		return nil
	}
	req := client.RouteRequest{Host: slug + ".localhost", Port: puerto, Owner: p.dueñoDeEntorno(ctx, slug, puerto)}
	_, err := p.Cliente.Routes.Add(ctx, req)
	var ae *client.Error
	if errors.As(err, &ae) && ae.Status == http.StatusConflict {
		// El nombre ya apunta a otro puerto. Solo se reemplaza si la ruta es
		// del mismo entorno (el entorno cambió de app): en un sistema compartido
		// la ruta de otra herramienta no se pisa, y el nombre sigue por el proxy
		// del daemon.
		switch propia, e := p.rutaEsDelEntorno(ctx, req); {
		case e != nil:
			err = e
		case !propia:
			p.log().Warn("pm ya tiene ese nombre en una ruta ajena; no se pisa y el nombre sigue por el proxy del daemon", "host", req.Host)
			return nil
		default:
			p.quitarRuta(ctx, req.Host)
			_, err = p.Cliente.Routes.Add(ctx, req)
		}
	}
	switch {
	case err == nil:
		p.recordarRuta(req.Host, req.Port)
	case esNoExiste(err):
		p.log().Info(sinRutaEnPM("rutas explícitas"), "host", req.Host)
	default:
		p.log().Warn("pm no publicó la ruta; el nombre sigue por el proxy del daemon", "host", req.Host, "error", err)
	}
	return nil
}

// rutaEsDelEntorno dice si la ruta explícita que pm tiene para req.Host es del
// entorno que publica: del mismo dueño, de otro dueño de amnesia con la misma
// tarjeta, o una ruta sin dueño que este adaptador puso antes.
func (p *Puertos) rutaEsDelEntorno(ctx context.Context, req client.RouteRequest) (bool, error) {
	rs, err := p.Cliente.Routes.List(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range rs {
		if r.Source != client.RouteExplicit || !strings.EqualFold(r.Host, req.Host) {
			continue
		}
		switch {
		case req.Owner != "" && strings.EqualFold(r.Owner, req.Owner):
			return true, nil
		case esDeAmnesia(r.Owner) && req.Owner != "" && mismaTarjeta(r.Owner, req.Owner):
			return true, nil
		case r.Owner == "":
			return p.publicada(r.Host, r.Port), nil
		}
		return false, nil
	}
	// Desapareció entre el conflicto y la lista: se puede volver a poner.
	return true, nil
}

// mismaTarjeta dice si dos dueños de pm de amnesia son de la misma tarjeta
// (el workspace puede diferir).
func mismaTarjeta(a, b string) bool {
	_, ta, oka := TarjetaDe(a)
	_, tb, okb := TarjetaDe(b)
	return oka && okb && strings.EqualFold(ta, tb)
}

// dueñoDeEntorno da el dueño en pm con el que se publica el nombre del entorno:
// el de amnesia que reservó en este adaptador (aunque el puerto sea uno
// observado, sin reserva, como el primer HTML de la app), si no, el del
// arriendo que tiene el puerto, y si no hay ninguno, vacío.
func (p *Puertos) dueñoDeEntorno(ctx context.Context, slug string, puerto int) string {
	p.mu.Lock()
	d, ok := p.dueños[slug]
	p.mu.Unlock()
	if ok {
		return DueñoPM(d)
	}
	return p.dueñoDe(ctx, puerto)
}

func (p *Puertos) recordarDueño(dueño string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dueños == nil {
		p.dueños = map[string]string{}
	}
	p.dueños[puertosentorno.SlugDe(dueño)] = dueño
}

func (p *Puertos) olvidarDueño(dueño string) {
	slug := puertosentorno.SlugDe(dueño)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dueños[slug] == dueño {
		delete(p.dueños, slug)
	}
	delete(p.publicadas, slug+".localhost")
}

func (p *Puertos) recordarRuta(host string, puerto int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.publicadas == nil {
		p.publicadas = map[string]int{}
	}
	p.publicadas[host] = puerto
}

func (p *Puertos) publicada(host string, puerto int) bool {
	pub, ok := p.puertoPublicado(host)
	return ok && pub == puerto
}

// puertoPublicado devuelve el puerto de la ruta que este adaptador puso para host.
func (p *Puertos) puertoPublicado(host string) (int, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	puerto, ok := p.publicadas[strings.ToLower(host)]
	return puerto, ok
}

// dueñoDe devuelve el dueño en pm del arriendo que tiene el puerto ("" si no hay).
func (p *Puertos) dueñoDe(ctx context.Context, puerto int) string {
	ls, err := p.Cliente.Leases.List(ctx, "")
	if err != nil {
		return ""
	}
	for _, l := range ls {
		if slices.Contains(l.Ports, puerto) {
			return l.Owner
		}
	}
	return ""
}

func (p *Puertos) soltarArriendos(ctx context.Context, ids []string) {
	for _, id := range ids {
		if err := p.Cliente.Leases.Delete(ctx, id); err != nil {
			p.log().Warn("pm no soltó un arriendo", "arriendo", id, "error", err)
		}
	}
}

func (p *Puertos) quitarRuta(ctx context.Context, host string) {
	if err := p.Cliente.Routes.Remove(ctx, host); err != nil && !esNoExiste(err) {
		p.log().Warn("pm no quitó una ruta", "host", host, "error", err)
	}
}
