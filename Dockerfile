FROM golang:1.26.5-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/authrail-mcp ./cmd/authrail-mcp

FROM alpine:3.23 AS mcp
ARG VERSION=development
ARG REVISION=unknown
LABEL org.opencontainers.image.version=$VERSION org.opencontainers.image.revision=$REVISION
RUN apk add --no-cache ca-certificates
COPY --from=build /out/authrail-mcp /usr/local/bin/authrail-mcp
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/authrail-mcp"]
