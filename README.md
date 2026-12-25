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
docker build --build-arg ENB_VERSION=0.4.6 --build-arg ENB_REVISION=local .
```

Published images are immutable digest-pinned entries in the Head-owned
`EasyNetworkBuilder/releases/node-stable.json`. This repository intentionally
does not keep a second Node version tree; the stable release workflow updates
the Head catalog after publishing the Docker image.

## Stable Release Metadata

The published GitHub Release body must include explicit migration metadata:

```text
from_versions: 0.4.2,0.4.2+86e8a989d57bd1c80b57498e7b51e28cc71086a7,0.4.3,0.4.3+068bf45dae8d88a7370c0374a56523fe76f8f44e,0.4.4,0.4.4+23ff546b4fff82dcafc446e00a70b2680df4020f
min_head: 0.4.3
```

The Head catalog is the only authoritative Node version tree. Configure the
`ENB_HEAD_REPO_TOKEN` secret with contents write access to the Head repository;
the release workflow uses it only to commit the new immutable catalog entry.
