# EasyNetworkBuilder Node

This repository contains the full GPLv3 ENB Node implementation, including the
embedded sing-box and Xray cores, host firewall/protection management and
container management. It is intentionally maintained separately from the MIT
Head repository.

The Node communicates with ENB Head over the documented v2 HTTP/WebSocket
protocol. Head does not link this repository or its GPL dependencies.

## License boundary

The Node component is GPLv3. sing-box, Xray-core and other dependencies retain
their own upstream licenses and notices. Distributions must provide the
corresponding source and license materials required by those licenses.

This repository is the source of the `node` component only. It does not
relicense third-party code.

## Build

```sh
go test ./...
go build -tags with_quic,with_utls ./
docker build -f deploy/Node.Dockerfile --build-arg ENB_VERSION=0.4.0 .
```

Published images are immutable digest-pinned entries in `releases/node-stable.json`.
