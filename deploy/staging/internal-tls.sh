#!/usr/bin/env bash
set -euo pipefail
umask 077
install -d -m 700 /etc/authrail/internal
cd /etc/authrail/internal
if [[ ! -e ca.pem ]]; then
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 3650 \
    -subj '/CN=AuthRail staging internal CA' -addext 'basicConstraints=critical,CA:TRUE' \
    -addext 'keyUsage=critical,keyCertSign,cRLSign' -keyout ca.key -out ca.pem
  chmod 644 ca.pem
fi
if [[ ! -e leaf.pem ]] || ! openssl x509 -in leaf.pem -checkend 2592000 -noout; then
  openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
    -subj '/CN=model-gateway' -keyout next.key -out next.csr
  openssl x509 -req -in next.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 365 \
    -extfile <(printf '%s\n' 'subjectAltName=DNS:model-gateway,DNS:gateway-adapter-tls' 'extendedKeyUsage=serverAuth' 'basicConstraints=critical,CA:FALSE') -out next.pem
  chown 10001:10001 next.key
  chmod 644 next.pem
  mv next.key leaf.key
  mv next.pem leaf.pem
  rm next.csr
fi
openssl verify -CAfile ca.pem -verify_hostname model-gateway leaf.pem
openssl verify -CAfile ca.pem -verify_hostname gateway-adapter-tls leaf.pem
