package gateway

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"github.com/AuthRail/authrail-mcp/internal/serviceauth"
	"math/big"
	"os"
)

type modelBackend struct {
	provider string
	host     string
	path     string
}

var modelBackends = []modelBackend{
	{"openai", "api.openai.com", "/v1/chat/completions"},
	{"anthropic", "api.anthropic.com", "/v1/messages"},
	{"google", "generativelanguage.googleapis.com", "/v1beta/openai/chat/completions"},
	{"deepseek", "api.deepseek.com", "/chat/completions"},
	{"xai", "api.x.ai", "/v1/chat/completions"},
	{"mistral", "api.mistral.ai", "/v1/chat/completions"},
	{"groq", "api.groq.com", "/openai/v1/chat/completions"},
}

const modelProxyHeader = "x-authrail-model-proxy"

func modelRoutes() ([]interface{}, error) {
	pins := os.Getenv("SERVER_SERVICE_PUBLIC_KEYS")
	if pins == "" {
		return nil, nil
	}
	keys, err := serviceauth.ParseServerKeys(pins)
	if err != nil {
		return nil, err
	}
	var jwks []map[string]string
	for _, key := range keys {
		der, err := x509.MarshalPKIXPublicKey(key)
		if err != nil {
			return nil, err
		}
		kid := sha256.Sum256(der)
		enc := base64.RawURLEncoding.EncodeToString
		jwks = append(jwks, map[string]string{"kid": enc(kid[:]), "alg": "RS256", "kty": "RSA", "use": "sig", "n": enc(key.N.Bytes()), "e": enc(big.NewInt(int64(key.E)).Bytes())})
	}
	data, err := json.Marshal(map[string]any{"keys": jwks})
	if err != nil {
		return nil, err
	}
	routes := make([]interface{}, 0, len(modelBackends))
	for _, backend := range modelBackends {
		routes = append(routes, map[string]interface{}{
			"name": "authrail-model-" + backend.provider,
			"matches": []interface{}{map[string]interface{}{
				"method": "POST",
				"path":   map[string]string{"exact": "/models/" + backend.provider + "/" + modelOperation(backend.provider)},
			}},
			"policies": map[string]interface{}{
				"jwtAuth": map[string]any{
					"issuer": "authrail-server", "audiences": []string{"authrail-model-gateway"},
					"jwks": string(data), "mode": "strict",
					"location": map[string]any{"header": map[string]string{"name": modelProxyHeader, "prefix": "Bearer "}},
				},
				"urlRewrite": map[string]interface{}{"path": map[string]string{"full": backend.path}},
				"retry":      map[string]interface{}{"attempts": 0, "codes": []int{}},
				"timeout":    map[string]interface{}{"requestTimeout": "60s", "backendRequestTimeout": "60s", "responseIdleTimeout": "60s"},
			},
			"backends": []interface{}{map[string]interface{}{
				"host": backend.host + ":443",
				"policies": map[string]interface{}{
					"backendTLS": map[string]string{"hostname": backend.host},
					"requestHeaderModifier": map[string]interface{}{
						"remove": []string{modelProxyHeader, "Cookie"},
						"set":    map[string]string{"Host": backend.host},
					},
				},
			}},
		})
	}
	return routes, nil
}

func modelOperation(provider string) string {
	if provider == "anthropic" {
		return "messages"
	}
	return "chat/completions"
}
