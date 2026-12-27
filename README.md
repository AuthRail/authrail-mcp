# AuthRail MCP

AuthRail helps organisations understand, govern and control what their AI systems do.
Gain visibility into AI operations, define rules using organisational policies,
control which actions AI systems can take, and require human approval for sensitive
decisions.

AuthRail MCP connects an assistant to an AuthRail workspace through the Model Context Protocol. With the user’s consent and organisation permissions, an assistant can prepare a Rail for review, look up an execution or invoke a named Model granted to its deployment. To connect an assistant, use `https://mcp.authrail.io` and follow the [connection guide](https://docs.authrail.io/docs/mcp).

This repository also contains the customer-side `authrail-protected-mcp` connector. It sits between a local MCP client and a downstream business tool, asks the sidecar to check the request, and checks the result before returning it to the caller.

[API reference](API.md) · [Architecture](ARCHITECTURE.md) ·
[Connection guide](https://docs.authrail.io/docs/mcp)

## Connect an assistant

1. Add `https://mcp.authrail.io` as a remote MCP server in your assistant.
2. Sign in, choose your organisation and review the access requested.
3. Ask the assistant to show the Models available to its deployment or look up a request you can access. The tools available depend on the permissions you grant.

## Choose a component

| Component | Use it for |
| --- | --- |
| [Hosted MCP server](cmd/authrail-mcp) | Serving workspace tools over HTTP with delegated user and organisation access. |
| [Protected MCP connector](cmd/authrail-protected-mcp) | Connecting a local MCP client to reviewed business tools through the customer's sidecar. |
| [Agent Gateway](https://github.com/AuthRail/authrail-agent-gateway) | Forwarding authorised work through the private gateway. |

The server retains approvals and execution records. A person reviews requests that require approval. The connector checks the result before releasing it to the caller. See the [tool reference](API.md) for individual operations and the [architecture](ARCHITECTURE.md) for the request flow.

## Run locally

Start the API and its dependencies using the
[server setup](https://github.com/AuthRail/authrail-server), then run these commands from the server repository:

```sh
docker compose build mcp
docker compose up -d --no-deps mcp
```

The MCP listener is available on host port 3016. `authrail-mcp health` checks API readiness.
For adapter and Gateway setup, see [AuthRail Agent Gateway](https://github.com/AuthRail/authrail-agent-gateway).

## Build and test

```sh
go build ./cmd/...
go test ./...
```

For the service options, run `go run ./cmd/authrail-mcp -help`. [Apache 2.0 license](LICENSE).

### Service authentication

Use a distinct AWS KMS RSA signing key for each of the MCP server, gateway adapter and API. Each deployed process needs its own AWS identity restricted to signing with its own key. Set `AWS_REGION` and `SERVICE_SIGNING_KEY_ARN` per process. The adapter verifies the API with `SERVER_SERVICE_PUBLIC_KEYS`. The API pins `MCP_SERVICE_PUBLIC_KEYS` and `GATEWAY_SERVICE_PUBLIC_KEYS` and verifies its own signed dispatch tickets with the server public keys. Clear legacy service token settings when switching modes. AgentGateway verifies the server signature and the dedicated `authrail-model-gateway` audience on model requests. The internal header is removed before forwarding.

The signed JWTs use RS256 and expire after five minutes. MCP and the adapter target `authrail-api`. The API targets `authrail-gateway`. Tokens identify services only. Keep TLS on deployed connections, isolate the signing identities and retain user and tool permission checks. Each public key setting holds one or two comma-separated base64 DER SPKI values from KMS GetPublicKey. For rotation, deploy both pins first, switch the signer, wait for the last old token to expire, then retire the old pin.

Local Compose reads the service key ARNs and public keys from the server repository's ignored .env. MCP and the gateway adapter call KMS directly and cache signed tokens in memory. See the server service authentication README for local setup.

## Local Git checks

Install Lefthook 2.2.4 and run `lefthook install` from this repository.
