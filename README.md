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

connect-agent is configured via environment variables (or snap options when installed as a snap):

| Env variable      | Snap key           | Description                                          |
|-------------------|--------------------|------------------------------------------------------|
| `MQTT_ENDPOINT`   | `mqtt-endpoint`    | Remote broker URL (e.g. `mqtts://broker.example.com:8883`) |
| `MQTT_EMAIL`      | `mqtt-email`       | User email for TMS device registration               |
| `MQTT_CERT_DIR`   | `mqtt-cert-dir`    | Directory containing TLS client certificate and key  |
| `MQTT_TMS_URL`    | `mqtt-tms-url`     | TMS base URL for device registration                 |
| `MQTT_TMS_CA_FILE`| `mqtt-tms-ca-file` | Path to a custom CA certificate for TMS TLS          |
| `MQTT_TMS_INSECURE`| `mqtt-tms-insecure`| Skip TLS verification for TMS (staging only)        |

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
