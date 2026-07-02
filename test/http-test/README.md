# http-test

A minimal strictly-confined snap that bundles `curl`, used to exercise
connect-agent's loopback HTTP endpoint (`127.0.0.1:8080`).

The agent identifies the calling snap via its cgroup, so requests **must** come
from a snap — a plain host `curl` is rejected with `403`. This snap provides
that snap-confined `curl`.

## Build & install

```sh
cd test/http-test
snapcraft pack
sudo snap install --dangerous http-test_0.1_amd64.snap
sudo snap connect http-test:network
```

## Usage

The first path segment selects the service (the local MQTT topic); the rest of
the path is forwarded to the external endpoint by the connector.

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
  --data '{"hello":"from-http-snap"}' \
  -w '\nHTTP_STATUS=%{http_code} TIME=%{time_total}s\n'
```

A `200` with a JSON echo of the request means the full HTTP→MQTT→connector path
is working. See [E2E_TESTING.md](../../E2E_TESTING.md) for the end-to-end setup.

## Remove

```sh
sudo snap remove http-test
```
