#!/bin/sh
# Run once on each respective host. Only exchange the public .crt files.
set -eu
umask 077
case "${1:-}" in
  home) name=panel.internal; purpose=serverAuth ;;
  vps) name=viewer.internal; purpose=clientAuth ;;
  *) echo 'usage: certificate.sh home|vps' >&2; exit 1 ;;
esac
test ! -e "$1.key" && test ! -e "$1.crt" || exit 1
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
  -keyout "$1.key" -out "$1.crt" -days 365 -subj "/CN=$name" \
  -addext "subjectAltName=DNS:$name" -addext "extendedKeyUsage=$purpose" \
  -addext "basicConstraints=critical,CA:FALSE" -addext "keyUsage=critical,digitalSignature"
