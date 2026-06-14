#!/bin/bash
# Generate self-signed certificates for testing

echo "[INFO] Generating self-signed TLS certificates"

openssl req -x509 -nodes -days 365 -newkey rsa:2048 \
    -keyout server.key -out server.crt \
    -subj "/CN=localhost" \
    -addext "subjectAltName=DNS:localhost,DNS:*.localhost"

if [ $? -eq 0 ]; then
    echo ""
    echo "Certificates generated successfully:"
    echo "  - server.crt (certificate)"
    echo "  - server.key (private key)"
    echo ""
    echo "Use with server:"
    echo "  ./gatewire-server --tls-cert server.crt --tls-key server.key"
else
    echo ""
    echo "Failed to generate certificates. Make sure OpenSSL is installed."
fi
