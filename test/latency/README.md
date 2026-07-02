# latency

`measure_latency.py` quantifies the latency overhead the telemetry **connect-agent** adds by
sending the **same** HTTP request two ways and comparing round-trip times:

```
direct     curl  →  https://<endpoint><path>
telemetry  curl  →  http://localhost:8080/<service><path>
                    → agent → EMQX → HTTP_PROXY connector → https://<endpoint><path>
```

The difference between the two medians is the cost of the extra MQTT round-trip and connector
hop. Both paths are exercised through the same confined [`http-test`](../http-test/) snap.

**Warm vs warm.** A real client (the Landscape snap, snapd) holds a long-lived connection: it pays
the TLS handshake once and reuses the warm connection for every request. To match that, each leg
runs a *single* `curl` process that performs `samples + 1` transfers over one reused (keep-alive)
connection; the first, cold transfer (carrying the one-time DNS + TCP + TLS handshake) is
discarded. Without this the direct leg would pay a fresh handshake on every call while the
connector's pooled HTTPS amortizes it — making telemetry look artificially faster. `curl`'s
`%{time_total}` is transfer time only, so `snap run` startup never enters the numbers.

Because telemetry strictly adds legs, the overhead is always **positive**; a negative result means
the two legs were not actually warm-vs-warm.

Stdlib Python 3 only — no dependencies to install.

## Prerequisites

- The agent installed and connected to a running telemetry stack, with a matching HTTP_PROXY
  connector for the service you are probing. See [`../../docs/SNAPD_DEMO.md`](../../docs/SNAPD_DEMO.md)
  and [`../../docs/LANDSCAPE_DEMO.md`](../../docs/LANDSCAPE_DEMO.md).
- The `http-test` snap installed (`http-test.curl`) with its `network` plug connected.
- Run with **sudo** — the agent only identifies root-owned callers.

## Usage

```bash
sudo ./measure_latency.py --service NAME --endpoint HOST --path PATH [options]
```

| Flag          | Required | Description                                                           |
|---------------|:--------:|-----------------------------------------------------------------------|
| `--service`   |   yes    | Agent service segment / local MQTT topic (e.g. `snapstore`, `landscape`) |
| `--endpoint`  |   yes    | Upstream host for the direct comparison (e.g. `api.snapcraft.io`)     |
| `--path`      |   yes    | Request path incl. any query string (e.g. `/v2/snaps/find?q=hello-world`) |
| `--method`    |    no    | HTTP method (default `GET`; auto `POST` when `--data` is set)         |
| `--data`      |    no    | Request body                                                         |
| `--header`    |    no    | Extra request header (repeatable)                                    |
| `--samples`   |    no    | Warm samples per path (default `20`; one extra cold transfer is discarded) |
| `--agent-url` |    no    | Agent base URL (default `http://localhost:8080`)                     |
| `--scheme`    |    no    | Upstream scheme for the direct path (default `https`)                |
| `--snap`      |    no    | Confined curl snap app (default `http-test.curl`)                    |
| `--direct-insecure` | no | Skip TLS verification on the **direct** leg only (`curl -k`); see note below |

> **`--direct-insecure` / CA certificates.** The `http-test` snap bundles no CA store, so its
> `curl` cannot verify an upstream HTTPS certificate on the **direct** leg. The telemetry leg is
> plain `http` to the agent (the connector does the upstream TLS), so it is unaffected. Pass
> `--direct-insecure` to add `-k` to the direct leg — TLS verification is sub-millisecond CPU and
> does not distort the comparison. Alternatively, stage `ca-certificates` in the `http-test` snap
> and omit the flag.

## Examples

Snap store metadata lookup:

```bash
sudo ./measure_latency.py --service snapstore --endpoint api.snapcraft.io \
  --path '/v2/snaps/find?q=hello-world&architecture=amd64' \
  --header 'Snap-Device-Series: 16' --header 'Accept: application/hal+json'
```

Landscape ping:

```bash
sudo ./measure_latency.py --service landscape --endpoint staging.landscape.canonical.com \
  --path '/ping' --method POST --data 'insecure_id=0' --direct-insecure
```

## Interpreting the output

```
path           n      min   median      p95     mean      max
----        ----     ----   ------     ----     ----     ----
direct        20     74.2     89.5    121.0     93.1    140.7
telemetry     20    101.8    128.3    173.6    134.0    201.4
(all times in milliseconds)

median latency overhead (telemetry − direct): 38.8 ms (43%)
```

- Compare **medians** — they are robust to the odd slow outlier.
- The meaningful figure is the **delta**, not the absolute values (which depend on your network
  path to the upstream, the cluster's location, and connector load).
- The overhead should be **positive** — telemetry adds an MQTT round-trip and a connector hop. A
  **negative** result means the legs were not warm-vs-warm (e.g. connection reuse failed on the
  direct leg); the script prints a warning when this happens.
- Both paths must return the same kind of response. A non-2xx/3xx status is fine for timing as
  long as **both** sides return it; the script warns if the failure counts differ.
