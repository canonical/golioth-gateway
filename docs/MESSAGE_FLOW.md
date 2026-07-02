# Message Flow: MQTT and HTTP

This document details how messages travel between a local snap, the connect-agent,
the cloud broker/connector, and back. It covers two transports the agent exposes
to local snaps:

- **MQTT** — snaps speak MQTT over a Unix domain socket (pub/sub, fire-and-forget
  or MQTT5 request/response).
- **HTTP** — snaps make synchronous HTTP requests to a loopback endpoint; the
  agent bridges each request to MQTT and returns the response on the same
  connection.

Both transports converge on the same remote broker connection and the same
global topic namespace.

---

## Key concepts

### Global topic namespace

Every message leaving the device is rewritten into a hierarchical global
namespace so the cloud can route it unambiguously:

```
/<accountID>/<deviceID>/<publisher>/<local-topic>
```

| Segment | Source | Example |
|---------|--------|---------|
| `accountID` | TMS account UUID (from device registration) | `3e1decd2-...` |
| `deviceID` | `<serial>.<model>.<brand>` from snapd | `48e9e0a9-....generic-classic.generic` |
| `publisher` | Snap store publisher of the connecting snap | `mqtt-test` |
| `local-topic` | Whatever the snap used locally | `telemetry/cpu` |

### Snap identity

The `publisher` segment is never trusted from the client; it is derived from
kernel-verified facts:

- **MQTT (Unix socket):** `SO_PEERCRED` gives the peer PID → `/proc/<pid>/cgroup`
  yields the snap name → snapd resolves the store publisher.
  (`internal/peercred`, `internal/hooks/auth.go`)
- **HTTP (TCP loopback):** the request's `RemoteAddr` → netstat maps the socket
  to a PID → same cgroup + snapd lookup as above.
  (`internal/httpserver/snapident.go`)

If identity cannot be established, the request is rejected (MQTT: connection
denied; HTTP: `403`).

---

## Case 1: MQTT — publish (device → cloud)

A snap publishes telemetry; it is rewritten and forwarded to the broker. This is
fire-and-forget from the snap's perspective.

```
┌─────────────┐      Unix socket MQTT        ┌──────────────────────────────┐
│  mqtt-test  │ ── PUBLISH telemetry/cpu ──▶ │        connect-agent         │
│   (snap)    │                              │  (mochi local broker + hook) │
└─────────────┘                              └───────────────┬──────────────┘
                                                             │ rewrite + forward
                                                             ▼
                                                  MQTT/TLS  /<acct>/<dev>/mqtt-test/telemetry/cpu
                                                             │
                                                             ▼
                                                       ┌───────────┐
                                                       │   EMQX    │
                                                       └───────────┘
```

### Step by step

1. **Connect / authenticate** — the snap opens the Unix socket. The hook's
   `OnConnectAuthenticate` extracts peer credentials, resolves the snap name and
   store publisher, and caches the publisher keyed by the mochi client ID.
   (`internal/hooks/auth.go`)
2. **Publish** — the snap sends `PUBLISH` on local topic `telemetry/cpu`. The
   hook's `OnPublish` fires. (`internal/hooks/bridge.go`)
3. **Topic rewrite** — `resolvePublishTopic` converts the local topic to the
   global namespace:
   ```
   telemetry/cpu
     → /3e1decd2-.../48e9e0a9-....generic-classic.generic/mqtt-test/telemetry/cpu
   ```
4. **Forward to broker** — `publishRemote` republishes the packet on the remote
   broker via the shared autopaho connection, carrying over MQTT5 properties
   (content-type, user-properties, and — for request/response — `response-topic`
   and `correlation-data`).
5. **PUBACK** — `OnPublish` returns the rewritten packet with no error, so mochi
   sends a PUBACK back to the snap. There are no local subscribers, so local
   fan-out is a no-op.

From here the cloud routes the message according to broker subscriptions — e.g.
a KAFKA connector via a shared subscription, or an HTTP_PROXY connector (Case 3).

---

## Case 2: MQTT — subscribe / deliver (cloud → device)

A snap subscribes to a local topic; matching global messages are delivered back
down and stripped to the local topic before the snap sees them.

```
┌─────────────┐    SUBSCRIBE commands/#     ┌──────────────────────────────┐
│   snap C    │ ──────────────────────────▶ │        connect-agent         │
│             │ ◀── PUBLISH commands/reboot │                              │
└─────────────┘                             └────────────────┬─────────────┘
        ▲  strip global prefix                               │ rewrite subscribe
        │                                                    ▼
        │                              SUBSCRIBE /<acct>/+/<publisher>/commands/#
        │                                                     │
        │                                                     ▼
        │                                               ┌───────────┐
        └──────────── inject to local subscriber ◀───── │   EMQX    │
                                                        └───────────┘
```

### Step by step

1. **Subscribe** — the snap subscribes to local `commands/#`. The hook's
   `OnSubscribe` rewrites it via `resolveSubscribeTopic`:
   ```
   commands/#
     → /3e1decd2-.../+/mqtt-test/commands/#
   ```
   Note the `+` in the **device** position: a snap can receive messages
   addressed to any device under the same account and publisher (fleet-wide
   commands). (`internal/hooks/bridge.go`)
2. **Remote subscribe** — `subscribeRemote` subscribes to the global filter on
   the broker, with `NoLocal: true` so the broker never echoes the device's own
   publishes back to it.
3. **Inbound message** — when the broker delivers a matching message, autopaho's
   `OnPublishReceived` handler runs. (`internal/hooks/bridge.go`)
4. **Demux** — the handler first checks whether the topic is in the reserved
   HTTP response subtree (`deliverHTTPResponse`, see Case 4). For a normal
   message it is **not**, so it proceeds to injection.
5. **Inject locally** — `injectPublish` republishes the message into the local
   mochi broker via the inline client, preserving MQTT5 properties.
6. **Strip prefix** — as the packet is encoded for the local subscriber,
   `OnPacketEncode` strips the global prefix back to the local topic — but only
   if the message is addressed to this device and publisher:
   ```
   /<acct>/<dev>/mqtt-test/commands/reboot  →  commands/reboot
   ```
7. **Deliver** — the snap receives `commands/reboot` as if it were a purely local
   message.

---

## Case 3: HTTP — synchronous request/response (device → cloud → device)

A snap makes an HTTP request to the agent's loopback endpoint. The agent bridges
it to MQTT, an HTTP_PROXY connector calls the external service, and the response
travels back to the **same** HTTP connection. The snap experiences an ordinary
blocking HTTP call.

```
┌─────────────┐                         ┌────────────────────────────────────────────┐
│  http-test  │  POST /httpbin/...      │                connect-agent               │
│   (snap)    │ ──────────────────────▶ │  HTTP endpoint :8080                       │
│             │                         │    │ identify snap (netstat→pid→snapd)     │
│             │                         │    │ build request envelope                │
│             │                         │    │ Request(): publish + block on corr-id │
│             │                         │    ▼                                       │
│             │                         │  shared remote MQTT connection (the hook)  │
│             │ ◀────────────────────── │    ▲ deliverHTTPResponse() unblocks call   │
└─────────────┘  HTTP 200 + body        └────┼───────────────────────────────────────┘
                                             │ request: /<acct>/<dev>/<pub>/httpbin
                                             │ response: /<acct>/<dev>/<pub>/_http-response/<corr>
                                             ▼
                                        ┌───────────┐    $share sub    ┌────────────────────┐
                                        │   EMQX    │ ───────────────▶ │  HTTP_PROXY conn.   │
                                        └───────────┘ ◀─────────────── │  → httpbingo.org    │
                                          publish response             └────────────────────┘
```

### Request shaping

```
POST /httpbin/anything/telemetry-smoke
       └──────┘ └──────────────────────┘
       service      forwarded path
```

The **first URL segment** is the service = the local MQTT topic. The **remaining
path** becomes the `path` field of the request envelope sent to the external
service. (`splitServicePath` in `internal/httpserver/server.go`)

### Step by step (request leg)

1. **HTTP request** — the snap's curl sends `POST /httpbin/anything/...` to
   `localhost:8080`. The handler in `internal/httpserver/server.go` runs.
2. **Identify the snap** — `snapIdentifier.identify(r.RemoteAddr)` maps the TCP
   connection to a PID (netstat), then to a snap name (cgroup) and store
   publisher (snapd). Failure → `403`. (`internal/httpserver/snapident.go`)
3. **Split service/path** — `splitServicePath` yields service `httpbin` and
   forwarded path `/anything/telemetry-smoke`.
4. **Build the envelope** — the handler reads the body and builds a
   `requestEnvelope`:
   ```json
   {
     "scheme": "https",
     "method": "POST",
     "path": "/anything/telemetry-smoke",
     "body": "{\"hello\":\"from-http-snap\"}",
     "headers": {"Content-Type": ["application/json"]}
   }
   ```
5. **Bridge to MQTT** — `bridge.Request(ctx, publisher, service, payload)` runs.
   (`internal/hooks/bridge.go`)
   - generates a random `correlation` id;
   - computes the request topic `/<acct>/<dev>/<publisher>/httpbin`;
   - computes a reserved response topic
     `/<acct>/<dev>/<publisher>/_http-response/<correlation>`;
   - registers the correlation id in the in-memory RPC registry
     (`internal/mqttrpc`) and obtains a channel;
   - publishes the request on the **shared** remote connection with MQTT5
     `response-topic` and `correlation-data` set;
   - **blocks** on the channel (bounded by `HTTP_REQUEST_TIMEOUT`, default 30s).

   > This path deliberately bypasses the mochi ACL pipeline — authorization is
   > delegated entirely to EMQX/TMS/OpenFGA in the cloud.

### Step by step (response leg)

6. **Connector handles it** — the HTTP_PROXY connector, subscribed via a shared
   subscription to `/+/+/+/httpbin`, deserializes the envelope, strips the
   `/<publisher>` prefix from `path`, calls the external service
   (`httpbingo.org`), and publishes a `responseEnvelope` back on the request's
   `response-topic`, echoing the `correlation-data`.
   ```json
   {"status-code": 200, "headers": {...}, "body": "..."}
   ```
7. **Response arrives at the agent** — autopaho's `OnPublishReceived` fires for
   the response topic. The agent subscribed once at startup to the reserved
   subtree `/<acct>/<dev>/+/_http-response/#` (in `OnStarted`), so it is
   listening for these.
8. **Demux to the RPC registry** — `deliverHTTPResponse` recognizes the
   `_http-response` topic segment, extracts the `correlation` (from
   `correlation-data`, or the trailing topic segment as fallback), and delivers
   the payload to the waiting channel via `mqttrpc.Deliver`. Because it is an
   HTTP response, it is **not** injected to local subscribers.
   (`internal/hooks/bridge.go`)
9. **Unblock and respond** — `bridge.Request` wakes up with the response payload.
   The HTTP handler decodes the `responseEnvelope` and writes its `status-code`,
   `headers`, and `body` to the HTTP `ResponseWriter`.
10. **Snap receives the HTTP response** — curl returns `HTTP 200` with the body —
    the upstream service's answer, returned verbatim on the original connection.

### HTTP status mapping (agent-generated vs pass-through)

| Condition | Result |
|-----------|--------|
| Happy path | Upstream `status-code` + headers + body, verbatim |
| Snap identity fails | `403` (agent) |
| Remote broker not ready | `503` (agent) |
| Timeout waiting for response | `504` (agent) |
| Unmarshalable response envelope | `502` (agent) |

Transport failures surface as agent 5xx; genuine upstream statuses (including
upstream 4xx/5xx) pass through unchanged.

---

## Case 4: how the two inbound paths are kept separate

Both normal MQTT deliveries (Case 2) and HTTP responses (Case 3) arrive through
the **same** autopaho `OnPublishReceived` handler. They are disambiguated by the
reserved response subtree:

```
OnPublishReceived(packet)
    │
    ├─ deliverHTTPResponse(packet)?
    │     topic contains "/_http-response/"  ──▶ YES ─▶ route to RPC registry
    │                                                   (Request() unblocks)
    │     │
    │     ▼ NO
    └─ injectPublish(packet)  ──▶ deliver to local MQTT subscribers
                                  (OnPacketEncode strips global prefix)
```

This guarantees HTTP responses never leak to local MQTT subscribers, and normal
MQTT messages never get mistaken for RPC responses. The `_http-response` segment
is reserved for this purpose.

---

## Side-by-side summary

| Aspect | MQTT | HTTP |
|--------|------|------|
| Local transport | Unix domain socket (MQTT) | TCP loopback `:8080` (HTTP) |
| Snap identity | `SO_PEERCRED` → cgroup → snapd | netstat → cgroup → snapd |
| Interaction model | Pub/sub (fire-and-forget) or MQTT5 req/resp | Synchronous request/response |
| Local→global rewrite | `OnPublish` / `OnSubscribe` | `bridge.Request` (built from URL) |
| Remote connection | Shared autopaho connection (hook-owned) | **Same** shared connection |
| Response routing | `injectPublish` → `OnPacketEncode` strip | RPC registry keyed by correlation id |
| Local ACL | mochi `OnACLCheck` (+ topic rules) | None — delegated to EMQX/TMS/OpenFGA |
| Cloud authorization | EMQX webhooks → TMS → OpenFGA | EMQX webhooks → TMS → OpenFGA |

---

## Code map

| Concern | Location |
|---------|----------|
| Local broker + listener wiring | `internal/server/server.go` |
| Hook lifecycle, remote connection, struct | `internal/hooks/hook.go` |
| MQTT publish/subscribe rewrite, forward, inject | `internal/hooks/bridge.go` |
| HTTP→MQTT `Request`, response demux, accessors | `internal/hooks/bridge.go` |
| Snap auth (MQTT, peercred) | `internal/hooks/auth.go` |
| Peer credentials + cgroup → snap name | `internal/peercred/peercred.go` |
| snapd publisher lookup | `internal/snapdclient/client.go` |
| HTTP endpoint, handler, envelopes, status mapping | `internal/httpserver/server.go` |
| HTTP snap identity (netstat) | `internal/httpserver/snapident.go` |
| Correlation-id RPC registry | `internal/mqttrpc/mqttrpc.go` |
