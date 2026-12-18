package gateway

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"testing"
)

func TestModelRouteTrust(t *testing.T) {
	t.Setenv("SERVER_SERVICE_PUBLIC_KEYS", "")
	if routes, err := modelRoutes(); err != nil || len(routes) != 0 {
		t.Fatal("routes without trusted server")
	}
	t.Setenv("SERVER_SERVICE_PUBLIC_KEYS", "bad")
	if _, err := modelRoutes(); err == nil {
		t.Fatal("invalid public key")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SERVER_SERVICE_PUBLIC_KEYS", base64.StdEncoding.EncodeToString(der))
	routes, err := modelRoutes()
	if err != nil || len(routes) != len(modelBackends) {
		t.Fatal("model routes missing")
	}
	for _, r := range routes {
		jwt := r.(map[string]any)["policies"].(map[string]any)["jwtAuth"].(map[string]any)
		if jwt["issuer"] != "authrail-server" || jwt["mode"] != "strict" || jwt["audiences"].([]string)[0] != "authrail-model-gateway" {
			t.Fatal("wrong service trust")
		}
	}
}
