FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS=linux
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" \
    -o /out/iptv-proxy ./cmd/iptv-proxy

FROM scratch
COPY --from=build /out/iptv-proxy /usr/local/bin/iptv-proxy
COPY configs/config.example.yaml /etc/iptv-proxy/config.yaml
ENTRYPOINT ["/usr/local/bin/iptv-proxy"]
CMD ["-c", "/etc/iptv-proxy/config.yaml"]
