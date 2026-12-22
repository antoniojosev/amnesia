#!/bin/sh
# Instala o actualiza amnesia en Linux (x86_64 o arm64), sin root:
#
#   curl -fsSL https://raw.githubusercontent.com/antoniojosev/amnesia/main/install.sh | sh
#
# Baja la release, comprueba su suma contra SHA256SUMS y que el binario arranca, lo deja en
# ~/.local/bin y, con systemd, activa (o reinicia) el servicio de usuario. Volver a ejecutarlo
# actualiza. Variables:
#   AMNESIA_VERSION=v0.2.0   una versión concreta (por defecto, la última)
#   AMNESIA_BIN_DIR=…        dónde instalar (por defecto ~/.local/bin)
#   AMNESIA_NO_SERVICE=1     no tocar el servicio de systemd
set -eu

REPO="antoniojosev/amnesia"
VERSION="${AMNESIA_VERSION:-latest}"
BIN_DIR="${AMNESIA_BIN_DIR:-$HOME/.local/bin}"

dice() { printf '%s\n' "$*"; }
paso() { printf '\n\033[1m%s\033[0m\n' "$*"; }
falla() { printf 'Error: %s\n' "$*" >&2; exit 1; }
hay() { command -v "$1" >/dev/null 2>&1; }

bajar() { # bajar <url> <archivo>
	if hay curl; then
		curl -fsSL --retry 3 -o "$2" "$1"
	elif hay wget; then
		wget -q -O "$2" "$1"
	else
		falla "hace falta curl o wget"
	fi
}

suma() { # suma <archivo>
	if hay sha256sum; then
		sha256sum "$1" | cut -d' ' -f1
	elif hay shasum; then
		shasum -a 256 "$1" | cut -d' ' -f1
	else
		falla "hace falta sha256sum o shasum para verificar la descarga"
	fi
}

case "$(uname -s)" in
Linux) ;;
Darwin) falla "amnesia aún no funciona en macOS" ;;
*) falla "este instalador es para Linux; en Windows baja amnesia-windows-amd64.exe de https://github.com/$REPO/releases/latest" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) falla "arquitectura no soportada: $(uname -m) (hay binarios para x86_64 y arm64)" ;;
esac

ARCHIVO="amnesia-linux-$ARCH.tar.gz"
if [ "$VERSION" = latest ]; then
	BASE="https://github.com/$REPO/releases/latest/download"
else
	case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
	BASE="https://github.com/$REPO/releases/download/$VERSION"
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT INT TERM

paso "Bajando amnesia ($VERSION, linux/$ARCH)"
bajar "$BASE/$ARCHIVO" "$TMP/$ARCHIVO" || falla "no se pudo bajar $BASE/$ARCHIVO"
bajar "$BASE/SHA256SUMS" "$TMP/SHA256SUMS" || falla "no se pudo bajar SHA256SUMS"

esperada="$(awk -v a="$ARCHIVO" '$2 == a || $2 == "*" a { print $1 }' "$TMP/SHA256SUMS")"
[ -n "$esperada" ] || falla "SHA256SUMS no trae $ARCHIVO"
[ "$(suma "$TMP/$ARCHIVO")" = "$esperada" ] || falla "la suma SHA-256 de $ARCHIVO no coincide con SHA256SUMS: no se instala nada"
dice "Suma SHA-256 verificada."

tar -xzf "$TMP/$ARCHIVO" -C "$TMP"
NUEVO="$TMP/amnesia-linux-$ARCH/amnesia"
VER="$("$NUEVO" version 2>/dev/null)" || falla "el binario descargado no arranca en este sistema"

paso "Instalando $VER en $BIN_DIR"
mkdir -p "$BIN_DIR"
ANTES=""
[ -x "$BIN_DIR/amnesia" ] && ANTES="$("$BIN_DIR/amnesia" version 2>/dev/null || true)"
# Copia y renombra: nunca deja un binario a medias, ni siquiera con el daemon corriendo.
cp "$NUEVO" "$BIN_DIR/.amnesia-nuevo"
chmod 755 "$BIN_DIR/.amnesia-nuevo"
mv -f "$BIN_DIR/.amnesia-nuevo" "$BIN_DIR/amnesia"
if [ -n "$ANTES" ] && [ "$ANTES" != "$VER" ]; then dice "Actualizado: $ANTES → $VER"; else dice "Instalado: $VER"; fi

case ":$PATH:" in
*":$BIN_DIR:"*) ;;
*) dice "Aviso: $BIN_DIR no está en tu PATH. Añádelo a tu shell, por ejemplo:"
	dice "  echo 'export PATH=\"$BIN_DIR:\$PATH\"' >> ~/.profile" ;;
esac

if [ "${AMNESIA_NO_SERVICE:-}" = 1 ]; then
	dice "Sin servicio (AMNESIA_NO_SERVICE=1): arráncalo con «$BIN_DIR/amnesia serve»."
elif ! hay systemctl || ! systemctl --user show-environment >/dev/null 2>&1; then
	dice "No hay systemd de usuario: arranca el daemon con «$BIN_DIR/amnesia serve»."
else
	paso "Servicio de systemd"
	"$BIN_DIR/amnesia" setup systemd >/dev/null
	systemctl --user daemon-reload
	if systemctl --user is-active --quiet amnesia.service; then
		systemctl --user restart amnesia.service
		dice "amnesia.service reiniciado con $VER."
	else
		systemctl --user enable --now amnesia.service
		dice "amnesia.service activado: arranca al iniciar sesión."
	fi
	if [ "$(loginctl show-user "$(id -un)" --property=Linger --value 2>/dev/null || true)" != yes ]; then
		resp=""
		if [ -r /dev/tty ] && [ -w /dev/tty ]; then
			printf '¿Seguir corriendo al cerrar tu sesión (loginctl enable-linger)? [s/N] ' >/dev/tty
			read -r resp </dev/tty || resp=""
		fi
		case "$resp" in
		s | S | si | sí | y | Y | yes) loginctl enable-linger "$(id -un)" && dice "Linger activado." ;;
		*) dice "Sin linger: el daemon se para al cerrar tu última sesión (actívalo con «loginctl enable-linger $(id -un)»)." ;;
		esac
	fi
	sleep 2 # que el daemon termine de arrancar antes de revisarlo
fi

# doctor existe desde v0.2.0.
if "$BIN_DIR/amnesia" doctor --help >/dev/null 2>&1; then
	paso "Revisión"
	"$BIN_DIR/amnesia" doctor || true
fi

paso "Listo"
dice "Abre la interfaz con:  amnesia open"
dice "Si amnesia te sirve, una estrella ayuda a que más gente lo encuentre: https://github.com/$REPO"
