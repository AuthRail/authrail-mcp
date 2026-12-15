package gateway

import (
	"os"
	"regexp"
)

var modelProxyTokenPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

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

func modelRoutes() []interface{} {
	token := os.Getenv("MODEL_GATEWAY_PROXY_TOKEN")
	if !modelProxyTokenPattern.MatchString(token) {
		return nil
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
				"authorization": map[string]interface{}{"rules": []interface{}{map[string]string{
					"allow": "'" + modelProxyHeader + "' in request.headers && request.headers['" + modelProxyHeader + "'] == '" + token + "'",
				}}},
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
	return routes
}

func modelOperation(provider string) string {
	if provider == "anthropic" {
		return "messages"
	}
	return "chat/completions"
}
