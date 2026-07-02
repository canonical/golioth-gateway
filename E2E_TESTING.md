# End-to-End Testing: MQTT & HTTP Snaps

This document describes how to manually validate the connect-agent against a live
telemetry deployment, exercising both the **MQTT data-producer path** and the
**HTTP request/response path** (the HTTP endpoint feature).

The flow being validated:

```
http-test snap ──curl──▶ connect-agent :8080 (HTTP endpoint)
   ──MQTT (tunnel :1883)──▶ EMQX ──shared sub──▶ HTTP_PROXY connector
   ──HTTPS──▶ external service (httpbingo.org) ──response──▶ back to the snap

mqtt-test snap ──MQTT (unix socket)──▶ connect-agent
   ──rewrite to global namespace──▶ EMQX broker
```

## Prerequisites

- A reachable telemetry deployment (e.g. the `telemetry-k8s` multipass VM).
- The following snaps installed locally:
  - `mqtt-test` — MQTT data producer (`mqtt-test.pub` / `mqtt-test.sub`, mosquitto clients).
  - `telemetry` (or `telemetry-cli`) — management CLI.
  - `snapcraft`, `lxd` — to build the agent and test client snaps.

## 1. Open the SSH tunnel to the deployment

The deployment's MQTT broker and TMS/Traefik ingress are exposed over an SSH
tunnel from the multipass host:

```sh
sudo ssh -N \
  -L 1883:10.64.140.43:1883 \
  -L 8443:10.64.140.43:443 \
  ubuntu@10.83.210.69 \
  -i /var/snap/multipass/common/data/multipassd/ssh-keys/id_rsa
```

- `1883` → EMQX MQTT listener (used by connect-agent).
- `8443` → Traefik HTTPS ingress (used by the telemetry CLI for TMS and device registration).

Verify the listeners are up:

```sh
ss -tlnp | grep -E ':1883|:8443'
```

## 2. Authenticate the telemetry CLI

Point the CLI at the tunnelled TMS route and log in (interactive OAuth browser flow):

```sh
export TELEMETRY_API_URL=https://localhost:8443/telemetry-telemetry-management-service
export TELEMETRY_INSECURE_TLS=true   # self-signed lab cert

telemetry login
telemetry whoami                     # note the account email + user ID
```

The **user ID** from `whoami` is the `account-id` that becomes the top-level
segment in every global MQTT topic. The device must register under the same
account so it shares a namespace with the connector.

## 3. Build and install the connect-agent snap

The published snap may not contain the HTTP endpoint; build from this branch:

```sh
cd ~/Projects/canonical/telemetry/agent
snapcraft pack
sudo snap install --dangerous connect-agent_0.1.1_amd64.snap
```

Connect the required interfaces (manual plugs):

```sh
sudo snap connect connect-agent:snapd-control
sudo snap connect connect-agent:system-observe
sudo snap connect connect-agent:network-observe   # REQUIRED: go-netstat reads /proc/net/tcp
```

> **Note:** `network-observe` is mandatory for the HTTP path. The agent
> identifies the calling snap by mapping the TCP connection to a PID via
> netstat (`/proc/<pid>/net/tcp`). Without this interface, AppArmor denies the
> read and every HTTP request fails with `403 could not identify calling snap`.

## 4. Configure and start the agent

Settings are applied via `snap set` and written to the agent's env file by the
configure hook:

```sh
sudo snap set connect-agent \
  mqtt-endpoint='mqtt://localhost:1883' \
  mqtt-email='<your-account-email>' \
  mqtt-tms-url='https://localhost:8443/telemetry-telemetry-management-service' \
  mqtt-tms-insecure='true'

snap services connect-agent          # should show: active
```

Verify startup — registration, broker connection, and HTTP endpoint:

```sh
sudo journalctl -u snap.connect-agent.connect-agent -n 40 --no-pager
```

Expected log lines:

- `device registered with TMS` with an `account_id`.
- `connected to remote MQTT broker`.
- `HTTP endpoint listening` `addr=127.0.0.1:8080`.

## 5. Create the HTTP_PROXY connector

The connector subscribes to the request topic on the broker and forwards to an
external HTTP service. The `topic` filter must match the global request shape
`/<account>/<device>/<publisher>/<service>`; `/+/+/+/httpbin` matches any
device/publisher publishing to the `httpbin` service.

```sh
telemetry create-connector \
  --type=HTTP_PROXY \
  --name=httpbin-proxy \
  --config='{"topic":"/+/+/+/httpbin","endpoint":"httpbingo.org","min-nodes":1}'

telemetry connectors                 # confirm it is listed and enabled
```

> `httpbingo.org` is used instead of `httpbin.org` because the latter
> frequently returns flaky `503`s. They expose the same API.

## 6. Build the HTTP client test snap

The HTTP caller must itself be a snap (the agent identifies it via its cgroup),
so a plain host `curl` is rejected. A minimal `curl`-bundling snap lives under
[`test/http-test`](test/http-test/snap/snapcraft.yaml):

```sh
cd ~/Projects/canonical/telemetry/agent/test/http-test
snapcraft pack
sudo snap install --dangerous http-test_0.1_amd64.snap
sudo snap connect http-test:network
```

## 7. Test the HTTP path

The first URL path segment selects the service (the local MQTT topic); the
remaining path is forwarded to the external endpoint.

```
POST /httpbin/anything/telemetry-smoke
       └──────┘└──────────────────────┘
       service     forwarded path
```

**GET:**

```sh
sudo snap run http-test.curl -sS -X GET \
  http://localhost:8080/httpbin/get \
  -w '\nHTTP_STATUS=%{http_code} TIME=%{time_total}s\n'
```

**POST with a JSON body:**

```sh
sudo snap run http-test.curl -sS -X POST \
  http://localhost:8080/httpbin/anything/telemetry-smoke \
  -H 'Content-Type: application/json' \
  --data '{"hello":"from-http-snap","ts":"e2e"}' \
  -w '\nHTTP_STATUS=%{http_code} TIME=%{time_total}s\n'
```

> The agent binds its HTTP endpoint to `127.0.0.1`. `localhost` works because it
> resolves to the IPv4 loopback; if your resolver tries IPv6 (`::1`) first,
> curl transparently falls back to IPv4.

**Expected:** `HTTP_STATUS=200` and a JSON body echoing the request (method,
path, headers, and `json` body). The agent log shows a corresponding
`bridged HTTP request to remote broker` line with the request topic and
correlation ID.

## 8. Test the MQTT data-producer path

`mqtt-test` connects over the Unix domain socket shared via the content
interface and publishes telemetry. The agent rewrites the local topic into the
global namespace and forwards it to the broker.

```sh
SOCK=/var/snap/mqtt-test/current/mqtt-socket/mqtt.sock

mqtt-test.pub -V mqttv5 --unix "$SOCK" \
  -t telemetry/cpu \
  -m '{"cpu":72,"host":"thinkpad"}'
```

Confirm the rewrite in the agent log:

```sh
sudo journalctl -u snap.connect-agent.connect-agent -n 10 --no-pager
```

Expected: `converted publish topic to global namespace`, mapping
`telemetry/cpu` → `/<account>/<device>/mqtt-test/telemetry/cpu`.

## 9. (Optional) MQTT request/response via the connector

The same connector can be driven directly over MQTT using MQTT5
request/response semantics — publish a request envelope with a `response-topic`
and subscribe to it for the reply:

```sh
SOCK=/var/snap/mqtt-test/current/mqtt-socket/mqtt.sock

# Subscribe for the response in one shell:
mqtt-test.sub -V mqttv5 --unix "$SOCK" -t 'httpbin-resp' -v

# Publish the request envelope in another shell:
mqtt-test.pub -V mqttv5 --unix "$SOCK" \
  -t httpbin \
  -D PUBLISH response-topic httpbin-resp \
  -m '{"scheme":"https","method":"GET","path":"/get","body":"","headers":{}}'
```

> The agent log confirms the round trip (`forwarded message from remote broker
> to local subscribers` → `stripped global namespace from topic`), though
> capturing the reply with `mosquitto_sub` can be timing-sensitive across
> separate short-lived connections.

## Request / response envelope reference

The agent and connector exchange these JSON envelopes (HTTP_PROXY contract):

**Request:**

```json
{
  "scheme": "https",
  "method": "GET",
  "path": "/anything/telemetry-smoke",
  "body": "",
  "headers": {"Content-Type": ["application/json"]}
}
```

**Response:**

```json
{
  "status-code": 200,
  "headers": {"Content-Type": ["application/json"]},
  "body": "..."
}
```

## Troubleshooting

| Symptom | Cause | Fix |
|---------|-------|-----|
| `403 could not identify calling snap` | `network-observe` not connected; netstat can't read `/proc/net/tcp` | `sudo snap connect connect-agent:network-observe` |
| `403` for a non-snap caller | Host `curl` has no snap cgroup | Use the `http-test` snap, not host `curl` |
| `503 remote broker connection not ready` (plain text) | Agent hasn't connected to the broker yet | Check the tunnel and `mqtt-endpoint`; inspect agent logs |
| `503` as an HTML page | The external service itself returned 503 | Retry / switch endpoint (e.g. `httpbingo.org`) |
| `504 timed out waiting for response` | No connector subscribed to the request topic, or it is down | Verify the connector `topic` filter matches and it is enabled |
| `502 invalid response from connector` | Malformed response envelope | Inspect connector logs |
| `MQTT_TMS_URL not set, skipping device registration` | Missing `mqtt-tms-url` | Set it via `snap set` and restart |

## Cleanup

```sh
telemetry delete-connector <connector-id>
sudo snap remove http-test
sudo snap remove connect-agent
# Ctrl-C the SSH tunnel
```
