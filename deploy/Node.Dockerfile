FROM --platform=$BUILDPLATFORM golang:1.27.3-alpine3.23 AS build
ARG TARGETOS
ARG TARGETARCH
ARG ENB_VERSION=0.4.2
ARG ENB_REVISION=unknown
WORKDIR /src
ENV GODEBUG=http2client=0 CGO_ENABLED=0
# Let the target build fetch only its dependencies. `go mod download` without
# arguments also downloads large Android/iOS libraries not used by Linux Nodes.
COPY . ./
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build GOOS=$TARGETOS GOARCH=$TARGETARCH go build -tags with_quic,with_utls -trimpath -ldflags="-s -w -X github.com/NodokaQwQ/EasyNetworkBuilder-Node/update.CurrentVersion=${ENB_VERSION}+${ENB_REVISION} -X github.com/NodokaQwQ/EasyNetworkBuilder-Node/update.Repo=NodokaQwQ/EasyNetworkBuilder-Node" -o /out/node .
FROM alpine:3.23
ARG ENB_VERSION=0.4.2
ARG ENB_REVISION=unknown
LABEL org.opencontainers.image.version=$ENB_VERSION org.opencontainers.image.revision=$ENB_REVISION org.opencontainers.image.source="https://github.com/NodokaQwQ/EasyNetworkBuilder-Node" org.opencontainers.image.licenses="GPL-3.0" io.enb.component="node" io.enb.node.line="gpl" io.enb.release.channel="stable"
RUN apk add --no-cache ca-certificates tzdata docker-cli docker-cli-compose && touch /.enb-node-container
WORKDIR /app
ENV GODEBUG=disablethp=1
COPY --from=build /out/node /app/node
RUN ln -s node /app/Lite-Plus-agent
COPY LICENSE /usr/share/licenses/enb/LICENSE
COPY LICENSE /usr/share/licenses/enb/node/LICENSE
ENTRYPOINT ["/app/node"]
CMD ["--help"]
