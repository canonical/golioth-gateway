# Pouch-Gateway HIL rig

Drives a real Pouch device over BLE through `pouch-gateway` into **Golioth**, and
asserts the uplink arrived by querying Golioth's REST API.

```
ESP32-S3  ──BLE/GATT──>  pouch-gateway  ──mTLS──>  gw.golioth.io
(bench device)           (bench host)              (cloud)
                                                        │
                            pytest   ──REST──>    api.golioth.io
```

## Bench

- **Host**: FRDM-IMX93, Ubuntu 26.04, BlueZ 5.85 up with `hci0` powered.
- **Device**: ESP32-S3 running the Golioth Pouch ESP-IDF port, already provisioned.
- **Gateway**: a `linux/arm64` `pouch-gateway` build, plus
  its mTLS client cert and key as **PEM** files.

## Running

Install the harness dependencies into a venv (pulls in the Golioth REST client):

```bash
python3 -m venv .venv
.venv/bin/python -m pip install -r tests/hil/requirements.txt
```

```bash
export GOLIOTH_API_KEY=...            # Golioth REST API key
export GOLIOTH_PROJECT=...            # e.g. moccasin-grubby-porpoise
export HIL_GATEWAY_CERT=/path/gateway.crt.pem
export HIL_GATEWAY_KEY=/path/gateway.key.pem

python -m pytest tests/hil -v \
  --peripheral-mac F0:9E:9E:39:67:B6 \
  --gateway-bin ~/pouch-gateway \
  --golioth-device my-device        # the device's cert CN
```

Credentials can come from env vars, so they stay off the command line.
Useful extras:

| Flag | Env | Default |
|------|-----|---------|
| `--pouch-server` | `HIL_POUCH_SERVER` | `https://gw.golioth.io` |
| `--golioth-api-url` | `GOLIOTH_API_URL` | `https://api.golioth.io` |
| `--uplink-timeout` | — | 240s |

The gateway's log for a run lands in the test's temp dir at `logs/gateway.log`,
and its tail is printed on failure.

## Layout

| Path | Purpose |
|------|---------|
| `conftest.py` | `gateway` and `golioth` fixtures |
| `harness/proc.py` | subprocess launch, log capture, clean stop |
| `harness/golioth.py` | Golioth REST access (wraps `python-golioth-tools`) |
| `test_uplink.py` | the end-to-end test |
