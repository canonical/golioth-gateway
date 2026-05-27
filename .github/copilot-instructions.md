# Canonical Telemetry Platform — Global Context

You are working on the **Canonical Telemetry Platform**, a system for collecting, routing, and managing MQTT telemetry data from Ubuntu devices running snaps. The platform enables bidirectional communication between edge devices and cloud services, with fine-grained authorization, pluggable connectors for external integrations, and a separate persistent message queue for remote device management.

## System Architecture

```
┌────────────────────────────────────────────────────────────────────────────────────────────────────────┐
│                                     DEVICE (Ubuntu Core / Classic)                                     │
│                                                                                                        │
│  ┌───────────┐  ┌───────────┐  ┌────────────┐          ┌────────────────────────────────────────────┐  │
│  │  Snap A   │  │  Snap B   │  │  Snap C    │          │            Connect-Agent (snap)            │  │
│  │(publisher)│  │(publisher)│  │(subscriber)│          │                                            │  │
│  └────┬──────┘  └────┬──────┘  └─────▲──────┘          │  ┌─────────────┐  ┌─────────────────────┐  │  │
│       │              │               │                 │  │ Local MQTT  │  │  Topic Rewriting    │  │  │
│       │    Unix socket (MQTT)        │                 │  │  Broker     │  │                     │  │  │
│       └──────────────┼───────────────┘                 │  │ (mochi-mqtt)│──│ local → global NS   │  │  │
│                      │                                 │  └─────────────┘  └─────────┬───────────┘  │  │
│                      └─────────────────────────────────┤  ┌─────────────┐            │              │  │
│                                                        │  │ Snap AuthN  │            │              │  │
│                                                        │  │ (peercred + │            │              │  │
│                                                        │  │  snapd API) │            │              │  │
│                                                        │  └─────────────┘            │              │  │
│                                                        └─────────────────────────────┼──────────────┘  │
└──────────────────────────────────────────────────────────────────────────────────────┼─────────────────┘
                                                                                       │
                                                                               MQTT/TLS (port 8883)
                                                                                       │
┌──────────────────────────────────────────────────────────────────────────────────────┼─────────────────┐
│                                     CLOUD (Kubernetes)                               │                 │
│                                                                                      │                 │
│  ┌───────────────────────────────────────────────────────────────────────────────────┼──────────────┐  │
│  │                         EMQX Broker (MQTT 5.0)                                    │              │  │
│  │                                                                                   │              │  │
│  │  • Accepts device connections (via Traefik ingress)                               │              │  │
│  │  • Webhook AuthN/AuthZ → TMS                                                      │              │  │
│  │  • Routes messages between devices and connectors                                 │              │  │
│  │  • Shared subscriptions for connector load balancing                              │              │  │
│  │  • Client attributes: extracts client-type from MQTT5 user properties             │              │  │
│  └──────────────────────────────────────────────────────────────────────────────────────────────────┘  │
│                         │                          │                                                   │
│           ┌─────────────┘                          └─────────────┐                                     │
│           ▼                                                      ▼                                     │
│  ┌─────────────────────────────┐                  ┌───────────────────────────────────────────┐        │
│  │  Telemetry Management       │                  │         Telemetry Connector               │        │
│  │  Service (TMS)              │                  │                                           │        │
│  │                             │                  │  ┌─────────────┐   ┌─────────────────┐    │        │
│  │  • EMQX auth webhooks       │ ◄── manages ───► │  │ HTTP_PROXY  │   │     KAFKA       │    │        │
│  │  • OAuth2 user login        │                  │  │ Nodes       │   │     Nodes       │    │        │
│  │  • Device registration      │                  │  └──────┬──────┘   └────────┬────────┘    │        │
│  │  • MQTT rule management     │                  │         │                   │             │        │
│  │  • Connector mgmt proxy     │                  └─────────┼───────────────────┼─────────────┘        │
│  └──────────┬──────────────────┘                            │                   │                      │
│             │                                               ▼                   ▼                      │
│             ▼                                     ┌──────────────┐    ┌──────────────┐                 │
│  ┌────────────────────────┐                       │   External   │    │    Kafka     │                 │
│  │  OpenFGA  │ PostgreSQL │                       │   HTTP API   │    │   Broker     │                 │
│  └────────────────────────┘                       └──────────────┘    └──────────────┘                 │
└────────────────────────────────────────────────────────────────────────────────────────────────────────┘

```

## Component Responsibilities

| Component | Role | Key Interfaces |
|-----------|------|----------------|
| **Connect-Agent** | On-device MQTT bridge. Authenticates local snaps, rewrites topics into global namespace, forwards to/from remote broker. | Unix socket (local MQTT), MQTT/TLS (remote), TMS HTTP (registration) |
| **EMQX Broker** | Central MQTT 5.0 message broker. Routes all pub/sub traffic. Delegates auth decisions to TMS via webhooks. | MQTT/TLS (devices), MQTT/TCP (connectors, internal), HTTP webhooks (TMS) |
| **TMS** | Management plane. Handles user auth (OAuth2), device registration, MQTT rule management (OpenFGA), and proxies connector management requests. | HTTP API (`APP_OPEN_PORT`, default 8085), Internal API (`APP_INTERNAL_PORT`, default 8081 local / 8084 charm) |
| **Telemetry Connector** | Subscribes to MQTT topics via shared subscriptions and forwards messages to external services. Supports multiple connector types with horizontal scaling. | HTTP API (port 8088), MQTT (shared subs to EMQX) |
| **Telemetry CLI** | User-facing CLI for managing devices, connectors, and MQTT rules. Talks to TMS API. | HTTP client → TMS |

## Repositories

| Repo | Module | Purpose | Deployment |
|------|--------|---------|------------|
| `connect-agent` | `github.com/canonical/connect-agent` | MQTT bridge: authenticates snaps, rewrites topics, forwards to remote broker | Snap |
| `telemetry-cli` | `github.com/canonical/telemetry-cli` | Device/connector/rule management CLI (Canonical CLI Standards) | Snap |
| `telemetry-connector` | `github.com/canonical/telemetry-connector` | Orchestrates MQTT connectors (HTTP_PROXY, KAFKA), manages nodes | Rock + Juju charm |
| `telemetry-management-service` | `github.com/canonical/telemetry-management-service` | Central auth/authz (OpenFGA, OAuth2), device registration, connector proxy | Rock + Juju charm |
| `message-queue-service` | `github.com/canonical/message-queue-service` | Persistent request/response queue for remote device management (confdb) | Rock + Juju charm |
| `telemetry-deployment` | — | Terraform modules for Juju/K8s deployment of the full stack | Terraform |
| `telemetry-cicd-workflows` | — | Reusable GitHub Actions workflows | CI only |

## Technology Stack

- **Language**: Go 1.26
- **HTTP framework**: Gin (`gin-gonic/gin`)
- **CLI framework**: Cobra (`spf13/cobra`)
- **Database**: PostgreSQL via `jackc/pgx/v5` connection pool
- **Migrations**: Tern (`jackc/tern/v2`)
- **MQTT broker**: EMQX 5 (deployed as `emqx-k8s` Juju charm)
- **MQTT clients**: `github.com/eclipse/paho.golang` (autopaho + paho MQTT5), `mochi-mqtt/server` (embedded broker in agent)
- **Authorization**: OpenFGA (`openfga/go-sdk`) — fine-grained tuple-based rules
- **Config**: Environment variables via `caarlos0/env/v11`
- **Logging**: `log/slog` with JSON output
- **Testing**: `stretchr/testify`, `testcontainers-go` for integration
- **Linting**: `golangci-lint` with ~26 linters
- **Build**: `justfile` (agent, cli) or `Makefile`/`Taskfile` (services)
- **Packaging**: Snapcraft (agent, cli) or Rockcraft + Charmcraft (services)
- **Deployment**: Juju on MicroK8s, Terraform for orchestration

## MQTT Topic Namespace

All messages on the remote broker use a hierarchical global namespace:

```
/<accountID>/<deviceID>/<publisherID>/<local-topic>
```

| Segment | Source | Example |
|---------|--------|---------|
| `accountID` | TMS user UUID (from device registration) | `a1b2c3d4-...` |
| `deviceID` | `<serial>.<model>.<brand>` from snapd device state | `ABC123.ubuntu-core-24.canonical` |
| `publisherID` | Snap store publisher ID of the connecting snap | `canonical` |
| `local-topic` | Whatever the snap uses locally | `sensor/temp`, `commands/reboot` |

**Rewriting rules:**

| Direction | Local (on device) | Global (on broker) |
|-----------|-------------------|--------------------|
| Publish | `sensor/temp` | `/<account>/<device>/<publisher>/sensor/temp` |
| Subscribe | `commands/#` | `/<account>/+/<publisher>/commands/#` |

The `+` wildcard in subscribe allows a device to receive messages addressed to any device under the same account and publisher — enabling fleet-wide commands.

## Data Flows

### Flow 1: Device → Cloud → External Service (Telemetry Push)

This is the primary telemetry flow: a snap on a device publishes data that reaches an external service via a connector.

```
Snap A publishes "sensor/temp" payload={"cpu": 72}
    │
    ▼ (Unix socket MQTT)
Connect-Agent
    │ 1. Authenticates snap via SO_PEERCRED → cgroup → snapd publisher lookup
    │ 2. Rewrites topic: sensor/temp → /<account>/<device>/<publisher>/sensor/temp
    │
    ▼ (MQTT/TLS to remote broker)
EMQX Broker
    │ 3. Calls POST /v1/broker/emqx/authenticate on TMS (validates device credentials)
    │ 4. Calls POST /v1/broker/emqx/authorize on TMS (checks OpenFGA rules for publish)
    │ 5. Routes message to matching subscribers
    │
    ▼ (MQTT shared subscription: $share/{connectorID}/+/+/+/sensor/temp)
Connector Node (KAFKA type)
    │ 6. Receives message, extracts payload
    │ 7. Writes to configured Kafka topic
    │
    ▼
Kafka Broker → downstream analytics
```

### Flow 2: External Service → Device (HTTP Proxy with Response)

This flow enables request/response communication between external HTTP services and devices. A device snap publishes an HTTP request; a connector forwards it to the external endpoint and publishes the response back.

```
Snap A publishes "request/httpbin" payload={method: "GET", path: "/ip", headers: {...}}
    │
    ▼ (same path as Flow 1: Unix socket → Agent → EMQX)
EMQX Broker
    │
    ▼ (shared subscription: $share/{connectorID}/+/+/+/request/httpbin)
Connector Node (HTTP_PROXY type)
    │ 1. Deserializes MQTT payload into HTTP request
    │ 2. Forwards to configured endpoint (e.g., httpbin.org)
    │ 3. Receives HTTP response
    │ 4. Serializes response and publishes to MQTT response topic
    │    (uses MQTT5 response-topic + correlation-data from original message)
    │
    ▼ (EMQX routes response back to device subscription)
Connect-Agent
    │ 5. Strips global prefix from topic
    │ 6. Delivers to local subscriber on matching topic
    │
    ▼ (Unix socket)
Snap A receives response on subscribed topic
```

**Key MQTT5 properties used in request/response:**
- `response-topic`: tells the connector where to publish the response
- `correlation-data`: correlates response with the original request
- `content-type`: preserved end-to-end
- `user-properties`: passed through (e.g., `client-type=device`)

### Flow 3: Cloud → Device (Push Command)

An external system (or another device) publishes a command that reaches a specific device.

```
External system (or connector) publishes to:
    /<account>/<device>/<publisher>/commands/reboot
    │
    ▼
EMQX Broker
    │ 1. Authorizes publish (TMS webhook)
    │ 2. Routes to subscribers matching /<account>/+/<publisher>/commands/#
    │
    ▼ (MQTT/TLS)
Connect-Agent (on target device)
    │ 3. Strips global prefix → delivers as "commands/reboot"
    │
    ▼ (Unix socket)
Snap C (subscribed to "commands/#") receives the command
```

### Flow 4: Device Registration (Bootstrap)

Before a device can publish/subscribe, it must register with TMS.

```
Connect-Agent starts on device
    │ 1. Reads device session macaroon from /var/lib/snapd/state.json
    │ 2. Reads device identity: serial, model, brand from snapd
    │
    ▼ (HTTPS)
TMS /v1/devices (POST)
    │ 3. Validates macaroon with Snap Device Gateway (snapdevicegw-url)
    │ 4. Associates device with user account
    │ 5. Creates default OpenFGA rules for the device
    │ 6. Returns account-id
    │
    ▼
Connect-Agent persists account-id to $SNAP_DATA/account-id
    │ 7. Connects to EMQX using device credentials
    │    (username=<deviceID>, password=<macaroon>, client-type=device)
    │
    ▼
EMQX authenticates via TMS webhook → device is connected
```

## Authentication & Authorization

### Device Authentication (EMQX → TMS)

When a device connects to EMQX, the broker calls TMS:
- `POST /v1/broker/emqx/authenticate` — validates device credentials (macaroon-based)
- Returns `allow` or `deny`

### Topic Authorization (EMQX → TMS)

For every publish/subscribe, EMQX calls:
- `POST /v1/broker/emqx/authorize` — checks OpenFGA rules
- OpenFGA model: deny-first with computed relations
  - Stored: `pubsub`, `pub`, `sub`, `none`
  - Computed: `can_publish` (pubsub|pub), `can_subscribe` (pubsub|sub), `deny_publish` (sub|none), `deny_subscribe` (pub|none)
- Flow: check deny → if matched, DENY → check allow → if matched, ALLOW → default DENY

### Connector Authentication

Connectors authenticate to EMQX differently from devices:
- Username: `connectorID`
- Password: generated token (stored in connector DB)
- MQTT5 user property: `client-type=connector`
- EMQX extracts `client-type` as a client attribute and passes it to TMS webhooks

### User Authentication (CLI/Web → TMS)

- OAuth2 flow via configured provider (e.g., Google)
- Session-based: cookie `tms-session` stored in browser/CLI credentials file

## Deployment Architecture

The production stack runs on Kubernetes via Juju, orchestrated by Terraform:

```
Terraform (telemetry-deployment)
    │
    ├── PostgreSQL (canonical/postgresql-k8s-operator)
    ├── OpenFGA (canonical/openfga-operator)
    ├── Traefik (canonical/traefik-k8s-operator) — TLS termination + routing
    ├── Self-Signed Certificates (or external TLS offer)
    │
    └── Core Module:
        ├── EMQX (emqx-k8s charm) — MQTT broker
        │     └── Traefik route for WSS/MQTTS ingress
        ├── TMS (telemetry-management-service charm)
        │     ├── ← PostgreSQL (database)
        │     ├── ← OpenFGA (authorization)
        │     └── ← Traefik (ingress)
        └── Connector (telemetry-connector charm)
              └── ← PostgreSQL (database)
```

EMQX is configured post-deployment to extract `client-type` from MQTT5 user properties as a client attribute, which TMS uses to distinguish device vs connector auth flows.
