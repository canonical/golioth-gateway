# snapd Store over the Telemetry Connect-Agent — Demo Setup

This document describes how to route **snapd's own store API traffic** through the telemetry
**connect-agent**, so a device's package management talks to the snap store **over MQTT
telemetry** — giving the platform visibility and policy over what a device installs and
refreshes.

```
snapd (system daemon)
  --> connect-agent HTTP endpoint (127.0.0.1:8080)
  --> EMQX broker
  --> snapstore-proxy HTTP_PROXY connector
  --> https://api.snapcraft.io
  --> response travels back through the same chain
```

> `snap find` and `snap install` route their store API calls through the agent.

This is a sibling demo to [`LANDSCAPE_DEMO.md`](LANDSCAPE_DEMO.md); both rely on the same
HTTP-endpoint plumbing and the `[]byte` envelope body described there.

---

## How snapd is identified (it is not a snap)

The agent derives the **publisher** topic segment from the kernel-attributed owner of the TCP
connection (`internal/httpserver/snapident.go` + `internal/peercred/peercred.go`):

- If the caller is a **snap**, its `/proc/<pid>/cgroup` names the snap, and the publisher is
  resolved via `snapdclient.FindSnap` (store publisher username/id).
- If the caller is an **allow-listed system service**, its cgroup leaf unit (minus
  `.service`) is used directly as the publisher. The allow-list is currently
  `{"snapd": true}` only; every other non-snap caller **fails closed**.

snapd is *not* a snap and has no snap cgroup, so this allow-list is what lets it route through
the agent as publisher `snapd` (rather than being rejected with a `403`).

---

## Prerequisites

- Access to the staging telemetry deployment. The connector is assumed to already be deployed
  with a compatible `[]byte`-body image (the agent and connector share the HTTP envelope wire
  format and must be a matched pair):
  - TMS: `https://telemetry.staging.canonical.com/stg-telemetry-k8s-telemetry-management-service`
  - MQTT broker: `mqtts://telemetry.staging.canonical.com:8883`
- The `telemetry` CLI configured and logged in:
  ```bash
  export TELEMETRY_API_URL=https://telemetry.staging.canonical.com/stg-telemetry-k8s-telemetry-management-service
  export TELEMETRY_OUTPUT=json
  telemetry login   # interactive OAuth
  ```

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

## Step 2 — Create the store HTTP_PROXY connector

```bash
telemetry create-connector --type=HTTP_PROXY --name=snapstore-proxy \
  --config='{"topic":"snapstore","endpoint":"api.snapcraft.io","min-nodes":1}'
```

### Topic → URL mapping

The agent maps the **first URL path segment** to the local MQTT topic (the "service"); the
remaining path (and query string) becomes the envelope path. The connector forwards
`endpoint + envelope-path` upstream. With the store base set to `.../snapstore/`, the service
segment is `snapstore`:

| snapd request URL                                    | Service / topic | Envelope path             | Upstream request                          |
|------------------------------------------------------|-----------------|---------------------------|-------------------------------------------|
| `http://localhost:8080/snapstore/v2/snaps/find?q=…`  | `snapstore`     | `/v2/snaps/find?q=…`      | `https://api.snapcraft.io/v2/snaps/find?q=…` |
| `http://localhost:8080/snapstore/v2/snaps/refresh`   | `snapstore`     | `/v2/snaps/refresh`       | `https://api.snapcraft.io/v2/snaps/refresh`  |

Authorization: a wildcard `pubsub` OpenFGA rule on `/<account-id>/#` covers the topic.

---

## Step 3 — Point snapd at the agent

snapd's `SNAPPY_FORCE_API_URL` overrides the store **base URL**. snapd preserves the base path
prefix (it joins `base.Path + "v2/snaps/..."`) and accepts plain `http://`. The first path
segment becomes the agent **service** / local topic — here, `snapstore`.

Create the systemd drop-in:

```bash
sudo tee /etc/systemd/system/snapd.service.d/store-override.conf >/dev/null <<'EOF'
[Service]
Environment=SNAPPY_FORCE_API_URL=http://localhost:8080/snapstore/
EOF

sudo systemctl daemon-reload
sudo systemctl restart snapd
```

> Write the drop-in directly (as above) rather than via `systemctl edit` — an empty editor
> buffer leaves the override unwritten.

### (Optional) verbose snapd HTTP logging

To see the exact requests and hosts snapd uses:

```bash
sudo tee /etc/systemd/system/snapd.service.d/debug-http.conf >/dev/null <<'EOF'
[Service]
Environment=SNAPD_DEBUG=1
Environment=SNAPD_DEBUG_HTTP=7
EOF

sudo systemctl daemon-reload
sudo systemctl restart snapd
```

---

## Step 4 — Exercise & verify

```bash
snap find hello-world
```

**Expected:** live store results. Verification points:

- **Agent log** — bridges the request on topic `/<account>/<device>/snapd/snapstore`
  (publisher `snapd` via the allow-list, *not* a 403).
- **Connector log** — `sending request to https://api.snapcraft.io/v2/snaps/find?architecture=amd64&...&q=hello-world`
  (the full query string rides through).
- **snapd debug log** (if enabled) — `GET /snapstore/v2/snaps/find ... Host: localhost:8080`
  with a store-gateway response (`X-View-Name: snapdevicegw.webapi_search_v2.snaps_find`,
  `Via: ... squid`).

### What routes through telemetry — and what does **not** (proven)

A `snap install hello-world` with verbose logging shows the boundary precisely:

| Traffic                                  | Through the agent? | Evidence                                                              |
|------------------------------------------|--------------------|----------------------------------------------------------------------|
| `sections`, `names`, `find` (metadata)   | ✅ Yes             | `Host: localhost:8080`                                                |
| `refresh` (install / update decision)    | ✅ Yes             | `Host: localhost:8080`, `X-View-Name: snapdevicegw.webapi_refresh.snap_refresh` |
| The `.snap` blob download                | ❌ **No — direct** | `Host: api.snapcraft.io` → `canonical-bos01.cdn.snapcraftcontent.com` |

**Why the blob bypasses the agent:** snapd follows that URL verbatim
(which then 302s to a CDN edge node). So the **control plane** (metadata + install decisions)
flows through telemetry, while the **bulk squashfs download** goes direct to the store + CDN —
the desirable outcome: full visibility and policy over *what* is installed without proxying
gigabytes through the agent.

> **Note:** `snap download` is implemented client-side in the `snap` CLI binary, **not** the
> snapd daemon, so it ignores `SNAPPY_FORCE_API_URL` (the env var is only set on
> `snapd.service`). Use `snap install` to exercise the daemon's store path.

---

## Step 5 — Measure the latency overhead

Routing through telemetry adds a hop (agent → EMQX → connector → upstream) versus snapd
talking to the store directly. To quantify that overhead, send the **same** store request
both ways and compare round-trip times with
[`test/latency/measure_latency.py`](../test/latency/measure_latency.py).

The script sends each request through the confined `http-test.curl` snap, so the per-call
`snap run` startup cost is identical on both sides and cancels out in the delta. It must run
with **sudo** (the agent only identifies root-owned callers).

```bash
sudo ./test/latency/measure_latency.py \
  --service snapstore \
  --endpoint api.snapcraft.io \
  --path '/v2/snaps/find?q=hello-world&architecture=amd64' \
  --header 'Snap-Device-Series: 16' \
  --header 'Accept: application/hal+json' \
  --samples 1000 \
  --direct-insecure
```

It runs `https://api.snapcraft.io/v2/snaps/find?…` directly and
`http://localhost:8080/snapstore/v2/snaps/find?…` through the agent, then prints a table:

```
path              n      min   median      p95     mean      max
----           ----     ----   ------     ----     ----     ----
direct         1000     23.2     29.9     54.0     34.4    249.4
telemetry      1000    200.5    228.4    367.2    252.0   3649.0
(all times in milliseconds)

median latency overhead (telemetry - direct): 198.5 ms (664%)
```

> The numbers above are from a 1000-sample run against the live staging deployment
> (`mqtts://telemetry.staging.canonical.com:8883`). The ~199 ms overhead is consistent with the
> Landscape result: the direct leg pays one WAN RTT (device ↔ store), while the telemetry leg
> pays two — device ↔ EMQX and connector ↔ store.
> Absolute values depend on your network path, the cluster location, and connector load.
>
> Both paths reach the same upstream (`api.snapcraft.io`), so the response sizes match and the
> only systematic difference is the telemetry bridge. A non-2xx response (e.g. the store
> returning `401`) is fine for timing as long as **both** paths return it — the script warns if
> the failure counts differ.

---

## Revert

```bash
sudo rm -f /etc/systemd/system/snapd.service.d/store-override.conf
sudo rm -f /etc/systemd/system/snapd.service.d/debug-http.conf
sudo systemctl daemon-reload
sudo systemctl restart snapd
```

