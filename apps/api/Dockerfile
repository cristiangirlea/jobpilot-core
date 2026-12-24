FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/seed ./cmd/seed

# The API with the claude and codex CLIs for LLM_PROVIDER=cli (docker build --target ai).
# No credentials here: the CLI's token comes from the environment at run time.
# npm 12 runs no install script unless it is named; claude's puts its program in place.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS ai
RUN apk add --no-cache nodejs npm libgcc libstdc++ ripgrep && \
    npm install -g --no-fund --no-audit --allow-scripts=@anthropic-ai/claude-code @anthropic-ai/claude-code@2.1.319 @openai/codex@0.167.0 && \
    npm cache clean --force && \
    adduser -D -h /home/jobpilot -u 10001 jobpilot
ENV HOME=/home/jobpilot USE_BUILTIN_RIPGREP=0 DISABLE_AUTOUPDATER=1
WORKDIR /app
COPY --from=build /out/api /out/seed /app/
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/app/api"]

# The default image: no AI CLIs.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e AS runtime
RUN adduser -D -H -u 10001 jobpilot
WORKDIR /app
COPY --from=build /out/api /out/seed /app/
# Numeric, so Kubernetes can check runAsNonRoot.
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/app/api"]
