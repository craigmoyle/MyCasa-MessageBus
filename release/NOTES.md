# Unreleased

- **Breaking: Socket.IO is removed.** `/v2/message_bus/socket.io` is gone. Use the WebSocket `GET /v2/message_bus/stream`: every event and action, one JSON text message each, with the same fields Socket.IO sent (`SourceID`, `Name`, `Properties`, `Timestamp`, `uuid`). Same auth as the other WebSocket routes. Install only with a UI that uses the stream.
- oapi-codegen v2, encoding/json instead of json-iterator, no more mholt/archiver.
- Fixed data races in the event and action WebSocket services.

# MyCasa-MessageBus v0.4.19

Dependency update: gorilla/websocket 1.5.3 (GHSA-w67g-5rqw-f597). Unused upstream files removed. No behaviour change intended.

# MyCasa-MessageBus v0.4.18 (security release, based on v0.4.4-3-alpha2)

## v0.4.21

Security fixes.

## v0.4.20

Redundant code removed: nothing you used changes.

## What changed

- **WebSocket / Socket.IO now need an access token from non-loopback callers.** The released build skipped JWT
  for any `GET` with `Upgrade: websocket`, so any LAN client got `101 Switching Protocols` on
  `GET /v2/message_bus/event/{id}` (and `/action/{id}`) with no token and could read every event. The `Upgrade`
  shortcut is gone (it also let `Upgrade: websocket` bypass auth on every other `GET` route).
  - Routes covered: `GET /event/{id}`, `GET /action/{id}`, `/socket.io` and `/socket.io/` (polling and websocket).
  - The token is read from the `Authorization` header (raw JWT, no `Bearer`) **or** from `?token=` on those routes only.
    All other REST routes stay header-only.
  - On those routes the token must be signed by UserService, have issuer `casaos` and an unexpired `exp`
    (so refresh tokens are rejected).
  - Callers on loopback still need no token (UserService's event listener connects to `127.0.0.1` directly).
- Fixed a deadlock: `Unsubscribe` (event and action WebSocket services) locked its mutex once per loop iteration, so
  when a subscriber that was not first in line disconnected, the whole bus hung (UserService's listener is always first
  on `local-storage`, so any second WebSocket client leaving could do it).
- Echo is now 4.16.x. Its `RealIP()` ignores `X-Forwarded-For` unless an extractor is set, so the router sets
  `ExtractIPFromXFFHeader` trusting only loopback. A forged `X-Forwarded-For: 127.0.0.1` from a LAN peer cannot
  reach the loopback exemption (covered by tests).
- The request log now records the path, not the URI, so `?token=` never reaches the logs.
- Dependency uplift (Go 1.26.12, echo, echo-jwt, kin-openapi, gobwas/ws, golang.org/x/*, ...). CasaOS-Common stays at v0.4.4-alpha2.

## Compatibility: install UI and MessageBus together

The MyCasa-UI released with the same set sends the access token on its Socket.IO connection.
**An old UI (v0.4.25 or earlier) with this MessageBus loses live updates** (its Socket.IO connection is refused with 401)
until the new UI is installed. The reverse (new UI, old MessageBus) works. Install both from the same release.
Anything else that connects to the bus from another machine (not via loopback) must send a token as well.

## Known leftovers

- `govulncheck` still reports 3 findings with no upstream fix (`mholt/archiver/v3`, `nwaples/rardecode`), reachable only
  through package init of CasaOS-Common's `utils/file`. The extraction functions are not called by the message bus.
- Pre-existing and left alone: `service.TestEventTypeService` is flaky (about 1 in 4 runs at the base tag; it publishes before
  the service goroutine has started).
- With echo < 4.16 `POST /action/{source}/{name}` panicked while binding path params; it now answers 200 as the API describes.
