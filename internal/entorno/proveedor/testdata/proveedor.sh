#!/bin/sh
# Proveedor de ejemplo para amnesia: habla el protocolo completo con datos de
# mentira. Cópialo y cambia cada rama por la llamada a tu herramienta.
#
# amnesia lo ejecuta como «proveedor.sh <verbo>», con JSON por stdin; todo lo
# que sale por stdout es la respuesta y stderr son logs.
set -eu

verbo="${1:-}"
entrada="$(cat)" # el JSON de entrada; aquí no hace falta leerlo

case "$verbo" in
  cargar)
    # Dos formas válidas de responder. Con EJEMPLO_FORMATO=env sale texto
    # «NOMBRE=valor» (como `doppler secrets download --no-file --format env`).
    if [ "${EJEMPLO_FORMATO:-json}" = "env" ]; then
      printf 'API_URL=https://api.example.test\n'
      printf 'TOKEN="abc 123"\n'
      printf 'WORKSPACE=%s\n' "${AMNESIA_WORKSPACE:-}"
    else
      printf '{"variables":{"API_URL":"https://api.example.test","TOKEN":"abc 123","WORKSPACE":"%s"}}\n' "${AMNESIA_WORKSPACE:-}"
    fi
    ;;
  compartir)
    printf '{"link":"https://share.example.test/s/abc123#clave","caduca":"2030-01-01T00:00:00Z"}\n'
    ;;
  traer)
    printf '{"variables":{"API_URL":"https://api.example.test"}}\n'
    ;;
  proyecto)
    printf '{"id":"p-%s","dsn":"https://llave@errores.example.test/1","panel":"https://errores.example.test/p/%s"}\n' \
      "${AMNESIA_ENV:-sin-entorno}" "${AMNESIA_ENV:-sin-entorno}"
    ;;
  resumen)
    printf '{"sin_resolver":2,"ultimos":[{"titulo":"panic: boom","veces":3,"ultima_vez":"2030-01-01T00:00:00Z","url":"https://errores.example.test/i/1"}]}\n'
    ;;
  borrar)
    printf '{}\n'
    ;;
  *)
    echo "verbo no soportado: $verbo" >&2
    exit 64 # «no sé hacer esto»: amnesia lo trata como no soportado
    ;;
esac
