# The MCP Access relay in a small image that runs as an unprivileged user. See the README.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /mcp-access-relay .

FROM scratch
COPY --from=build /mcp-access-relay /mcp-access-relay
USER 65534:65534
EXPOSE 19470
# Arguments after the image name are added, such as -trust-proxy.
ENTRYPOINT ["/mcp-access-relay", "-listen", ":19470"]
