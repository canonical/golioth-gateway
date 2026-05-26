---
description: 'Component context for the connect-agent MQTT bridge'
applyTo: '**/*.go'
---

# Connect-Agent Component Context

**Module**: `github.com/canonical/connect-agent`
**Build**: `justfile` — `just build`, `just test`, `just snap`, `just lint`

## Package Map

| Package | Purpose |
|---------|---------|
| `cmd/connect-agent/` | Entry point, signal handling |
| `internal/config/` | Env var loading, device state, TLS |
| `internal/server/` | Mochi-mqtt local broker, Unix socket listener |
| `internal/hooks/` | MQTT event handlers: auth, topic rewriting, bridging |
| `internal/peercred/` | SO_PEERCRED extraction, snap name from cgroup |
| `internal/snapdclient/` | Snapd REST API client (Unix socket) |
| `internal/tmsclient/` | TMS device registration HTTP client |

## Key Architecture Notes

- **No HTTP API** — pure MQTT bridge
- **No database** — state file: `$SNAP_DATA/account-id`
- Uses `testify/require` + `testify/assert` for testing
- Embedded mochi-mqtt broker on Unix socket with hook pipeline
- Remote autopaho MQTT5 client with auto-reconnect (`CleanStartOnInitialConnection=false`, `SessionExpiryInterval=60`)
- Snap daemon with strict confinement

## MQTT Hook Pipeline

Hooks: `OnConnectAuthenticate`, `OnPublish`, `OnSubscribe`, `OnPacketEncode`

| File | Responsibility |
|------|---------------|
| `auth.go` | SO_PEERCRED → `/proc/<pid>/cgroup` → snap name → snapd publisher lookup |
| `bridge.go` | Topic rewriting + message forwarding to/from remote broker |
| `hook.go` | Lifecycle events, `OnPacketEncode` (strip global prefix before local delivery) |

## Topic Namespace

```
/<account-uuid>/<serial.model.brand>/<publisher-id>/<local-topic>
```

- Publish: local `sensor/temp` → `/<account>/<device>/<publisher>/sensor/temp`
- Subscribe: local `commands/#` → `/<account>/+/<publisher>/commands/#`
- Anti-impersonation via snapd known-account validation

## MQTT Features

- `NoLocal=true` on remote subscriptions (no echo)
- Preserves MQTT5 properties: response-topic, correlation-data, content-type, user-properties
- Retain flag forwarding, configurable QoS (default 1)

## Key Config Vars

`MQTT_ENDPOINT`, `MQTT_SOCKET_PATH`, `MQTT_QOS`, `MQTT_TMS_URL`, `MQTT_EMAIL`, `LOG_LEVEL`

Snap configure hook maps `snap set` keys → env vars → restart service.
