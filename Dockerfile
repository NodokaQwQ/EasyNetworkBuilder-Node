FROM alpine:3.21

WORKDIR /app

# Docker buildx 会在构建时自动填充这些变量
ARG TARGETOS
ARG TARGETARCH

# Historical standalone artifact input; ENB releases build deploy/easytier/Node.Dockerfile.
COPY Lite-Plus-agent-${TARGETOS}-${TARGETARCH} /app/node
COPY LICENSE /usr/share/licenses/enb/node/LICENSE

RUN chmod +x /app/node && ln -s node /app/Lite-Plus-agent

# Node detects this marker before attempting host updates or relocation.
RUN apk add --no-cache ca-certificates tzdata docker-cli docker-cli-compose && touch /.enb-node-container

ENV GODEBUG=disablethp=1

ENTRYPOINT ["/app/node"]
# 运行时请指定参数
# Please specify parameters at runtime.
# eg: docker run enb-node -e example.com -t token --enable-remote-control=false
CMD ["--help"]
