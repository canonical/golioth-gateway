# Landscape over the Telemetry Connect-Agent — Demo Setup

This document describes how to route the [landscape-client-core](https://github.com/canonical/landscape-client-core)
HTTP exchange through the telemetry **connect-agent**, so a device's Landscape client talks to
a Landscape server **entirely over MQTT telemetry** — no direct network connection from the
client to Landscape.

```
landscape-client-core (root daemon)
  --> connect-agent HTTP endpoint (127.0.0.1:8080)
  --> EMQX broker
  --> landscape-proxy HTTP_PROXY connector
  --> https://staging.landscape.canonical.com
  --> response travels back through the same chain
```

> **Status:** Throwaway demo. Validated end-to-end on 2026-06-05 against the staging Landscape SaaS.

---

## Prerequisites

- Access to the staging telemetry deployment:
  - TMS: `https://telemetry.staging.canonical.com/stg-telemetry-k8s-telemetry-management-service`
  - MQTT broker: `mqtts://telemetry.staging.canonical.com:8883`
- The `telemetry` CLI configured:
  ```bash
  export TELEMETRY_API_URL=https://telemetry.staging.canonical.com/stg-telemetry-k8s-telemetry-management-service
  telemetry login   # interactive OAuth
  ```
- A Landscape account. This demo uses the staging SaaS:
  - Server: `https://staging.landscape.canonical.com`
  - `account-name`: `snap-management-demo` (the account **Name**/slug, *not* the display title)
  - No registration key required.

---

## Step 1 — Build & install the agent

```bash
cd ~/Projects/canonical/telemetry/agent
snapcraft pack
sudo snap install --dangerous connect-agent_0.1.1_amd64.snap
```

Configure and connect interfaces:

```bash
sudo snap set grfdXIiz3T5sFqCHdhL7a3hX6Fi9ANrF/connect-agent/mqtt-admin \
  endpoint=mqtts://telemetry.staging.canonical.com:8883 \
  email=<your-email> \
  tms-url=https://telemetry.staging.canonical.com/stg-telemetry-k8s-telemetry-management-service

sudo snap connect connect-agent:var-lib-snapd-state-json
sudo snap connect connect-agent:snapd-control
sudo snap connect connect-agent:system-observe
sudo snap connect connect-agent:connect-agent-mqtt-admin
sudo snap connect connect-agent:network-observe   # required: go-netstat reads /proc/net/tcp
```

---

## Step 2 — Create the Landscape HTTP_PROXY connector

A **single** connector handles both the message system and ping. Endpoint is host-only, no scheme — the connector defaults to `https`.

```bash
telemetry create-connector --type=HTTP_PROXY --name=landscape-proxy \
  --config='{"topic":"landscape","endpoint":"staging.landscape.canonical.com","min-nodes":1}'
```

### Topic → URL mapping

The agent maps the **first URL path segment** to the local MQTT topic (the "service"); the
remaining path becomes the envelope path. The connector then **ignores the service segment**
and forwards `endpoint + envelope-path` upstream (it only strips the publisher prefix, which
never matches `message-system` or `ping`, so that is a no-op). Both routes therefore land on the
same `landscape` topic and the same connector:

| Client URL                                          | Service / topic  | Envelope path     | Upstream request                                          |
|-----------------------------------------------------|------------------|-------------------|-----------------------------------------------------------|
| `http://localhost:8080/landscape/message-system`    | `landscape`      | `/message-system` | `https://staging.landscape.canonical.com/message-system`  |
| `http://localhost:8080/landscape/ping`              | `landscape`      | `/ping`           | `https://staging.landscape.canonical.com/ping`            |

Authorization: a wildcard `pubsub` OpenFGA rule on `/<account-id>/#` covers all of these topics.

---

## Step 3 — Validate the path (optional sanity check)

Using a small test snap that bundles `curl`, send a request through the `landscape` connector.
Run it with **sudo** — the agent can only identify root-owned client processes via netstat.

```bash
sudo snap run http-test.curl -sS -i -X POST \
  http://localhost:8080/landscape/ping --data 'insecure_id=0'
```

Expected: `HTTP/1.1 200 OK` with `Server: TwistedWeb/...`. A real response from the Landscape
server proves the full round-trip works, and the agent logs `bridged HTTP request to remote broker`.

---

## Step 4 — Install & configure the Landscape client

```bash
# Install (no client code change is needed — its URL validator accepts http://).
sudo snap install --dangerous \
  ~/Projects/canonical/landscape-client-core/landscape-client-core_26.04_amd64.snap

# Connect interfaces (network auto-connects).
sudo snap connect landscape-client-core:snapd-control
sudo snap connect landscape-client-core:system-observe
sudo snap connect landscape-client-core:hardware-observe
sudo snap connect landscape-client-core:mount-observe

# Point the client at the agent and register against staging.
sudo snap set landscape-client-core \
  url=http://localhost:8080/landscape/message-system \
  ping-url=http://localhost:8080/landscape/ping \
  account-name=snap-management-demo \
  computer-title=telemetry-demo \
  exchange-interval=60
```

### Gotcha: crash-loop on first install

The daemon auto-starts on install **before** `snap set` is applied, so it crash-loops with
`missing required config` and systemd gives up after 5 attempts. After configuring, reset and
restart:

```bash
sudo systemctl reset-failed snap.landscape-client-core.landscape-client-core.service
sudo snap restart landscape-client-core
```

---

## Step 5 — Verify the exchange

Watch both logs:

```bash
journalctl -u snap.connect-agent.connect-agent -f &
journalctl -u snap.landscape-client-core.landscape-client-core -f
```

A successful registration looks like:

```
exchange: server message: type="set-id"
exchange: registered successfully (secure-id="Jug..." insecure-id="659")
exchange: client-seq=1 server-client-seq=2 server-ack=<nil>
exchange: server message: type="accepted-types"
```

- `set-id` / `registered successfully` — the bpickle register request reached Landscape and it
  issued a real secure-id (binary body survived the base64 round-trip).
- The repeating `client-seq` / `server-client-seq` lines — the steady-state exchange loop is
  running over telemetry.
- `dropped N message(s) with types not in server accepted list` — normal; the client queues
  message types the server has not opted into yet.

The device (`computer-title=telemetry-demo`) appears under **Computers** in the
`snap-management-demo` organisation on staging (as **Pending** if the account requires manual
authorisation — accept it in the UI).

---

## Step 6 — Measure the latency overhead

Routing through telemetry adds a hop (agent → EMQX → connector → Landscape) versus the client
talking to the server directly. To quantify that overhead, send the **same** Landscape request
both ways and compare round-trip times with
[`test/latency/measure_latency.py`](../test/latency/measure_latency.py).

The script sends each request through the confined `http-test.curl` snap. To be fair it compares
**warm against warm**: a real client (the Landscape snap) holds a long-lived connection and pays
the TLS handshake once, so each leg runs a single `curl` that does `samples + 1` transfers over
one reused connection and discards the first (cold) one. It must run with **sudo** (the agent only
identifies root-owned callers). The lightweight `/ping` endpoint is a good probe — it is a small
POST with a fast, fixed-size response:

```bash
sudo ./test/latency/measure_latency.py \
  --service landscape \
  --endpoint staging.landscape.canonical.com \
  --path '/ping' \
  --method POST \
  --data 'insecure_id=0' \
  --samples 1000 \
  --direct-insecure
```

It runs `https://staging.landscape.canonical.com/ping` directly and
`http://localhost:8080/landscape/ping` through the agent, then prints a table:

```
path              n      min   median      p95     mean      max
----           ----     ----   ------     ----     ----     ----
direct         1000     25.1     31.1     68.8     37.2    222.7
telemetry      1000    194.9    206.4    340.6    222.0    495.4
(all times in milliseconds)

median latency overhead (telemetry - direct): 175.3 ms (564%)
```

> **`--direct-insecure` is needed here.** The `http-test` snap bundles no CA store, so its
> `curl` cannot verify the upstream TLS certificate on the **direct** leg (the telemetry leg is
> plain `http` to the agent, so it is unaffected). The flag adds `-k` to the direct leg only.
> TLS verification is sub-millisecond CPU and does not distort the timing — the network
> round-trips happen either way.
>
> The numbers above are from a 1000-sample run against the live staging deployment
> (`mqtts://telemetry.staging.canonical.com:8883`). The ~175 ms overhead is expected: the direct
> leg pays **one** WAN RTT (device ↔ Landscape), while the telemetry leg pays **two** — device ↔
> EMQX and connector ↔ Landscape. The extra WAN RTT plus broker and
> connector processing account for the difference. Absolute values depend on your network path,
> the cluster location, and connector load.
>
> **Why `/ping` and not `/message-system`.** The message-system exchange requires a valid
> bpickle body and a registered `secure-id` header, so it cannot be replayed verbatim with
> `curl`; and its response size varies with pending message state, adding noise. `/ping` is
> unauthenticated, fixed-size, and identical whether the Landscape client or `curl` sends it,
> making it the cleanest like-for-like probe of the transport overhead the client experiences.

---

## Reference

| Item                  | Value                                                                 |
|-----------------------|-----------------------------------------------------------------------|
| Account / device      | account-id `3e1decd2-72ea-47d9-a19e-effd155114e4`                      |
| `landscape-proxy`     | id `1365817e-4919-4b07-9a38-859bb6044d66`, topic `/+/+/+/landscape`   |
| Connector image       | `localhost:32000/telemetry-connector:dev` (charm resource `app-image`) |
| Agent HTTP endpoint   | `127.0.0.1:8080`                                                      |

### HTTP envelope wire format (agent ↔ connector)

The `body` field is a Go `[]byte`, which `encoding/json` represents as a base64 string on the
wire — binary-safe with no manual encoding in the code.

```jsonc
// Request
{ "scheme": "https", "method": "POST", "path": "/message-system",
  "body": "<base64>", "headers": { "X-Message-Api": ["..."] } }

// Response
{ "status-code": 200, "headers": { ... }, "body": "<base64>" }
```
