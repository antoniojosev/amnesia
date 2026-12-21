package distros

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/antoniojosev/amnesia/internal/dialogo"
)

// Sugerencia es la raíz propuesta para un workspace en una distro y los repos que
// ya hay en ella. Es la misma forma que GET /api/workspaces/sugerir de un daemon,
// para que la hoja «Nuevo workspace» funcione igual antes de instalar amnesia.
type Sugerencia struct {
	Raiz       string   `json:"raiz"`
	Gestionada bool     `json:"gestionada"`
	Existe     bool     `json:"existe"`
	Repos      []string `json:"repos"`
}

// ErrRuta: la carpeta no sirve como raíz (mensaje apto para la persona).
var ErrRuta = errors.New("ruta inválida")

var nombreWsRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}$`)

// scriptSugerir lee la raíz y el nombre del workspace por stdin (una línea cada
// uno) y responde, una cosa por línea: «H <home>», «G» si la raíz es la gestionada
// (~/amnesia/<nombre>), «F» si cae fuera del home, «E» si existe, y «R <repo>» por
// cada checkout principal (carpeta con .git como directorio) directamente debajo.
const scriptSugerir = `IFS= read -r r || r=""
IFS= read -r n || n=""
printf 'H %s\n' "$HOME"
if [ -z "$r" ]; then
  [ -n "$n" ] || exit 0
  r="$HOME/amnesia/$n"
  echo G
fi
printf 'P %s\n' "$r"
[ -d "$r" ] || exit 0
h=$(cd "$HOME" 2>/dev/null && pwd -P)
real=$(cd "$r" 2>/dev/null && pwd -P) || exit 0
case "$real" in "$h"|"$h"/*) ;; *) echo F; exit 0 ;; esac
echo E
for d in "$r"/*/; do
  [ -d "$d.git" ] || continue
  b=${d%/}
  printf 'R %s\n' "${b##*/}"
done
exit 0
`

// Sugerir propone la raíz de un workspace en la distro (~/amnesia/<nombre> si raiz
// va vacía) y lista sus repos, sin que la distro tenga amnesia: lo resuelve una
// shell de la distro vía wsl.exe. La raíz debe ser absoluta y caer en su home.
func (s *Servicio) Sugerir(ctx context.Context, distro, raiz, nombre string) (Sugerencia, error) {
	if _, err := s.buscar(ctx, distro); err != nil {
		return Sugerencia{}, err
	}
	raiz = strings.TrimSpace(raiz)
	if raiz != "" && (!strings.HasPrefix(raiz, "/") || strings.ContainsAny(raiz, "\r\n\x00")) {
		return Sugerencia{}, fmt.Errorf("%w: la raíz debe ser una ruta de Linux absoluta (/home/…)", ErrRuta)
	}
	if nombre != "" && !nombreWsRe.MatchString(nombre) {
		nombre = ""
	}
	out, err := s.Runner.Run(ctx, strings.NewReader(raiz+"\n"+nombre+"\n"), "-d", distro, "--exec", "sh", "-c", scriptSugerir)
	if err != nil {
		return Sugerencia{}, fmt.Errorf("leyendo carpetas de %s: %w", distro, err)
	}
	return parsearSugerencia(out)
}

func parsearSugerencia(out []byte) (Sugerencia, error) {
	sug := Sugerencia{Repos: []string{}}
	var home string
	fuera := false
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), "\r")
		switch {
		case strings.HasPrefix(l, "H "):
			home = l[2:]
		case strings.HasPrefix(l, "P "):
			sug.Raiz = l[2:]
		case l == "G":
			sug.Gestionada = true
		case l == "F":
			fuera = true
		case l == "E":
			sug.Existe = true
		case strings.HasPrefix(l, "R "):
			sug.Repos = append(sug.Repos, l[2:])
		}
	}
	if fuera {
		return Sugerencia{}, fmt.Errorf("%w: la raíz debe estar dentro de %s", ErrRuta, home)
	}
	if sug.Raiz == "" && home != "" {
		sug.Raiz = home
	}
	return sug, nil
}

// Dialogo abre el selector de carpetas nativo de Windows en una carpeta de una
// distro (ruta UNC) y devuelve la ruta elegida tal cual. Lo cumple *dialogo.Servicio.
type Dialogo interface {
	ElegirUNC(ctx context.Context, inicial string) (elegida string, cancelado bool, err error)
}

// ElegirCarpeta abre el diálogo nativo de Windows dentro de la distro, aunque no
// tenga amnesia, y devuelve la ruta de Linux elegida. Abre en inicial si existe
// dentro del home de la distro; si no, en el home. Una carpeta de Windows, de otra
// distro o fuera del home es ErrRuta.
func (s *Servicio) ElegirCarpeta(ctx context.Context, distro, inicial string) (ruta string, cancelado bool, err error) {
	d := s.Dialogo
	if d == nil {
		return "", false, dialogo.ErrSinDialogo
	}
	ini, err := s.Sugerir(ctx, distro, "", "")
	if err != nil {
		return "", false, err
	}
	if inicial = strings.TrimSpace(inicial); strings.HasPrefix(inicial, "/") {
		if sug, err := s.Sugerir(ctx, distro, inicial, ""); err == nil && sug.Existe {
			ini = sug
		}
	}
	elegida, cancelado, err := d.ElegirUNC(ctx, dialogo.UNC(distro, ini.Raiz))
	if err != nil || cancelado {
		return "", cancelado, err
	}
	linux, err := dialogo.ALinux(elegida, distro)
	if err != nil {
		return "", false, fmt.Errorf("%w: %s", ErrRuta, strings.TrimPrefix(err.Error(), dialogo.ErrRuta.Error()+": "))
	}
	sug, err := s.Sugerir(ctx, distro, linux, "")
	if err != nil {
		return "", false, err
	}
	if !sug.Existe {
		return "", false, fmt.Errorf("%w: la carpeta no existe: %s", ErrRuta, linux)
	}
	return linux, false, nil
}
