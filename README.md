# connect-agent

[![License][LIC-BADGE]][LIC]

[LIC-BADGE]: https://img.shields.io/badge/License-Apache_2.0-blue.svg
[LIC]: https://opensource.org/licenses/Apache-2.0

connect-agent is a snap daemon that bridges local snaps to the Canonical Telemetry cloud. It
runs a local MQTT broker over a Unix domain socket, authenticates connecting snaps using
kernel-verified peer credentials, rewrites topics into a global namespace, and forwards
messages to a remote MQTT broker.

## Components

This repository hosts two independent daemons:

- **connect-agent** (`cmd/connect-agent`) — bridges local MQTT traffic from
  snaps to a remote MQTT broker.
- **pouch-gateway** (`cmd/gateway`) — bridges BLE-connected MCUs to a
  Pouch-compatible HTTP server (Golioth). Requires system BlueZ 5.65+.

## Connect architecture

```
┌─────────────┐   mqtt-socket    ┌──────────────────────────────────────────────────┐
│  snap (pub) │ ────────────────▶│                  connect-agent                   │
└─────────────┘   Unix socket    │                                                  │
                                 │  ┌──────────────┐      ┌──────────────────────┐  │
┌─────────────┐                  │  │ local broker │ ───▶ │  topic rewriting     │  │
│  snap (sub) │ ────────────────▶│  │ (mochi-mqtt) │      │  /<accountID>/       │  │   MQTT/TLS
└─────────────┘                  │  └──────────────┘      │  /<deviceID>/        │  │ ──────────▶  EMQX
                                 │                        │  /<publisher>/<topic>│  │
                                 │  ┌──────────────┐      └──────────────────────┘  │
                                 │  │ snap authn   │  snapd API + peer credentials  │
                                 │  │ (publisher   │                                │
                                 │  │  resolution) │                                │
                                 │  └──────────────┘                                │
                                 └──────────────────────────────────────────────────┘
```

### Topic namespace

Local topics are rewritten into a global namespace on the remote broker:

| Direction | Local topic | Global topic |
|-----------|-------------|--------------|
| Publish   | `metrics/cpu` | `/<accountID>/<deviceID>/<publisher>/metrics/cpu` |
| Subscribe | `metrics/#`   | `/<accountID>/+/<publisher>/metrics/#` |

Where:
- `<accountID>` — TMS user UUID, assigned at device registration
- `<deviceID>` — `<serial>.<model>.<brand>` from snapd's device state
- `<publisher>` — snap store publisher of the connecting snap, resolved via the snapd API.
  Sideloaded snaps (`--dangerous`/devmode) have no store publisher and are assigned the
  reserved `local` namespace instead.

### Snap authentication

When a snap connects to the local Unix socket, connect-agent:

1. Reads kernel peer credentials from the socket (PID, UID)
2. Resolves the PID to a snap name via the cgroup hierarchy
3. Looks up the snap's store publisher via the snapd API
4. Grants or denies the connection accordingly

Non-snap processes (e.g. system services) are denied.

### Device registration

On startup, connect-agent registers the device with the Telemetry Management Service (TMS)
using the device session macaroon from snapd's `state.json`. Registration associates the
device with a user account and returns an account ID used for topic namespacing. The account
ID is persisted to disk so subsequent restarts skip re-registration.

## Configuration

When installed as a snap, connect-agent is configured via **ConfDB** (or via environment variables when running from source):

### ConfDB (Snap)

Configuration is managed via ConfDB views (`mqtt-admin` and `gateway-admin`). The `<publisher-account-id>` is the Snap Store publisher ID (`grfdXIiz3T5sFqCHdhL7a3hX6Fi9ANrF`), not the TMS device UUID.

ConfDB is currently experimental in snapd, so enable the feature first:

```bash
sudo snap set system experimental.confdb=true
```

Before using ConfDB on a system without the publisher assertions pre-installed, pull and acknowledge the trust chain from the Snap Store:

```bash
# Acknowledge publisher account and key
snap known --remote account account-id=grfdXIiz3T5sFqCHdhL7a3hX6Fi9ANrF > /tmp/account.assert
sudo snap ack /tmp/account.assert

snap known --remote account-key public-key-sha3-384=mJei9DeH8QLQVuKPzeezAAL3eqUywFSgFUhMg2u_7VEgSPts7z_itfk3CNZ4LIwo > /tmp/account-key.assert
sudo snap ack /tmp/account-key.assert

# Acknowledge the confdb-schema assertion from the Store
snap known confdb-schema --remote account-id=grfdXIiz3T5sFqCHdhL7a3hX6Fi9ANrF name=connect-agent > /tmp/connect-agent-confdb-schema.assert
sudo snap ack /tmp/connect-agent-confdb-schema.assert
```

*(Note: `snap/connect-agent-confdb-schema.assert` is also committed in the repository for reference and visibility).*

```bash
# Set MQTT broker and registration settings
sudo snap set <publisher-account-id>/connect-agent/mqtt-admin \
  endpoint=mqtts://broker.example.com:8883 \
  email=device@example.com \
  tms-url=https://tms.example.com \
  qos=1 \
  tms-insecure=false

# Read current MQTT configuration
sudo snap get <publisher-account-id>/connect-agent/mqtt-admin

# Configure gateway service
sudo snap set <publisher-account-id>/connect-agent/gateway-admin \
  server-address=https://pouch.example.com \
  insecure-tls=false

# Read current gateway configuration
sudo snap get <publisher-account-id>/connect-agent/gateway-admin
```

### Configuration keys

#### MQTT service (`mqtt-admin` view)

| Env variable           | ConfDB field (`mqtt-admin`) | Description                                          |
|------------------------|-----------------------------|------------------------------------------------------|
| `MQTT_ENDPOINT`        | `endpoint`                  | Remote broker URL (e.g. `mqtts://broker.example.com:8883`) |
| `MQTT_EMAIL`           | `email`                     | User email for TMS device registration               |
| `MQTT_QOS`             | `qos`                       | MQTT quality-of-service level (0, 1, or 2; default 1)|
| `MQTT_TMS_URL`         | `tms-url`                   | TMS base URL for device registration                 |
| `MQTT_TMS_INSECURE`     | `tms-insecure`              | Skip TLS verification for TMS (staging only)        |
| `MQTT_BROKER_INSECURE`  | `broker-insecure`           | Skip TLS verification for the broker (staging only)|
| `LOG_LEVEL`            | `log-level`                 | Log verbosity (DEBUG, INFO, WARN, ERROR)             |

#### Gateway service (`gateway-admin` view)

| Env variable                      | ConfDB field (`gateway-admin`) | Description                                          |
|-----------------------------------|--------------------------------|------------------------------------------------------|
| `GATEWAY_SERVER_ADDRESS`          | `server-address`               | Pouch HTTP server URL (required to run)             |
| `GATEWAY_INSECURE_TLS`            | `insecure-tls`                 | Skip TLS verification for server (staging only)      |
| `GATEWAY_SERVER_CERT_PATH`        | `server-cert-path`             | Path to broker/server certificate                    |
| `GATEWAY_SERVER_UPLINK_PATH`      | `server-uplink-path`           | HTTP path used for device uplinks                    |
| `GATEWAY_SERVER_DEVICE_CERT_PATH` | `server-device-cert-path`      | Path to device certificate                           |
| `GATEWAY_CERT_CACHE_TTL_SECONDS`  | `cert-cache-ttl-seconds`       | Server certificate cache TTL (default 86400)         |
| `GATEWAY_BLE_TARGET_MACS`         | `ble-target-macs`              | Comma-separated BLE peripheral MAC addresses         |
| `GATEWAY_CRT_PEM_B64`             | `crt-pem-b64`                  | Base64-encoded client certificate PEM (secret)       |
| `GATEWAY_KEY_PEM_B64`             | `key-pem-b64`                  | Base64-encoded client private key PEM (secret)       |

## Building and installing

Install build dependencies:

```bash
sudo snap install snapcraft --classic
sudo snap install lxd
lxd init --auto
```

Build, install and connect all interfaces in one step:

```bash
just snap
```

Or step by step:

```bash
# Build the snap
just pack

# Install in devmode
just install

# Connect required interfaces
just connect
```

### Required snap interfaces

| Interface                  | Purpose                                               |
|----------------------------|-------------------------------------------------------|
| `var-lib-snapd-state-json` | Read snapd device state (`/var/lib/snapd/state.json`) |
| `snapd-control`            | Query the snapd API to resolve snap publisher info    |
| `system-observe`           | Read procfs to resolve peer credentials from PID      |
| `confdb`                   | Custodian of `mqtt-admin` and `gateway-admin` views   |

Client snaps must connect their `mqtt-socket` plug to connect-agent's slot:

```bash
just connect-client <snap-name>
```

## Development

Run locally (without building a snap):

```bash
# Copy .env.example to .env and fill in your settings
cp .env.example .env

just run-local
```

View logs (snap):

```bash
just logs
```

Run tests:

```bash
go test ./...
```

### Regenerating mocks

Test mocks are generated by [mockery](https://github.com/vektra/mockery)
(testify-style), configured by `.mockery.yml`. Regenerate them after changing
any mocked interface:

```bash
go generate ./...
```

That runs the `//go:generate` directives, which invoke a pinned mockery version
via `go run` (no global install required):

```bash
go run github.com/vektra/mockery/v3@v3.7.0
```

## License

[Apache License 2.0](LICENSE)
