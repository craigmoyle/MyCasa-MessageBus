# MyCasa-MessageBus

This is the MyCasa fork of IceWhale's [CasaOS-MessageBus](https://github.com/IceWhaleTech/CasaOS-MessageBus). [MyCasa](https://github.com/craigmoyle/MyCasa) is a maintained fork of CasaOS, which is end-of-life upstream. It is not affiliated with or endorsed by IceWhale.

The message bus accepts events and actions from the CasaOS services and delivers them to subscribers over HTTP and WebSocket. UserService listens on it. `GET /v2/message_bus/stream` is a WebSocket that carries every event and action, one JSON text message each; it replaces Socket.IO, so a client that still uses `/socket.io` gets no live updates. The API is described in [openapi.yaml](api/message_bus/openapi.yaml).

## Version

v0.4.21, based on upstream tag `v0.4.4-3-alpha2` (reports 0.4.4 upstream; this build reports 0.4.18). Release: [v0.4.21](https://github.com/craigmoyle/MyCasa-MessageBus/releases/tag/v0.4.21); asset `linux-amd64-casaos-message-bus-v0.4.21.tar.gz` (with a `.sha256` file next to it).

## What MyCasa changed

- **WebSocket routes need an access token from non-loopback callers.** The upstream build let any LAN client open `/v2/message_bus/event/{id}` without a token and read every event. Loopback callers need none. **An old UI (v0.4.25 or earlier) loses live updates with this version**; install the matching UI (`update.sh` does).
- Fixed a deadlock in `Unsubscribe`.
- Echo 4.16.x with an `IPExtractor` that trusts only loopback, so a forged `X-Forwarded-For` cannot reach the loopback exemption. Covered by tests.
- The request log records the path, not the URI, so `?token=` never reaches the logs.
- Dependencies raised, Go 1.26.12. Three findings with no upstream fix remain (not called by the bus).
- Reproducible build, release workflow, Dependabot, actions on Node 24.

Details, compatibility and known leftovers: [release/NOTES.md](release/NOTES.md).

## Build

`release/build.sh` builds `dist/linux-amd64-casaos-message-bus-<version>.tar.gz` and its `.sha256`. It needs Go 1.26.12 and network access (`go generate`, modules). Reproducible run in Docker:

```bash
docker run --rm --platform linux/amd64 -v "$PWD":/src -w /src golang:1 release/build.sh
```

The header of the script lists the options.

## Release

Push a tag `v*` that matches `release/VERSION`. The workflow `.github/workflows/release-craig.yml` builds the tarball and uploads it, with its `.sha256`, to the GitHub release for that tag. Upstream's workflows are disabled (`*.disabled`).

## Install and update

This component is installed as part of the MyCasa release set, not on its own. On an existing CasaOS install:

```bash
curl -fsSLo update.sh https://raw.githubusercontent.com/craigmoyle/MyCasa/main/update.sh
sudo bash update.sh --check
sudo bash update.sh
```

See the [MyCasa README](https://github.com/craigmoyle/MyCasa#readme) for scope, what is tested, rollback, and the other components.
Binaries, services, config paths (`/etc/casaos`, `/var/lib/casaos`), Go module paths and release asset names keep the CasaOS names on purpose, so existing installs and updates keep working.

## Credits and licence

CasaOS was created by IceWhale Technology and its contributors. MyCasa keeps upstream's history and licence: Apache License 2.0, in [LICENSE](LICENSE). Not endorsed by IceWhale. Upstream: <https://github.com/IceWhaleTech/CasaOS-MessageBus>.
