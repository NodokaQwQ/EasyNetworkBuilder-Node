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
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -tags with_quic,with_utls -o Lite-Plus-agent-linux-amd64 ./
docker build --build-arg ENB_VERSION=0.4.0 --build-arg ENB_REVISION=local .
```

Published images are immutable digest-pinned entries in the Head-owned
`EasyNetworkBuilder/releases/node-stable.json`. This repository intentionally
does not keep a second Node version tree; the stable release workflow updates
the Head catalog after publishing the Docker image.

## Stable Release Metadata

The published GitHub Release body must include explicit migration metadata:

```text
from_versions: 0.4.0,0.2.21
min_head: 0.4.2
```

The Head catalog is the only authoritative Node version tree. Configure the
`ENB_HEAD_REPO_TOKEN` secret with contents write access to the Head repository;
the release workflow uses it only to commit the new immutable catalog entry.
