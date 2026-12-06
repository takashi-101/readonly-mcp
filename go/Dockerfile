# readonly-mcp（Go 版）を HTTP で動かすコンテナ。
# 文書は /docs に読み取り専用でマウントするか、別のイメージで COPY して使う。
#   docker build -t readonly-mcp ./go
#   docker run --rm -p 8080:8080 -e READONLY_MCP_TOKEN=... -v "$PWD/docs:/docs:ro" readonly-mcp
FROM golang:1.24 AS build
WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/readonly-mcp ./cmd/readonly-mcp

# シェルも持たない最小のイメージで、root 以外の利用者として動かす
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/readonly-mcp /readonly-mcp
ENV PORT=8080
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/readonly-mcp", "--root", "/docs", "--log", "-"]
