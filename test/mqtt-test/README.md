# mqtt-test

A minimal strictly-confined snap that bundles `mosquitto-clients`
(`mosquitto_pub` / `mosquitto_sub`), used to exercise connect-agent's local MQTT
broker: snap authentication, topic rewriting, and message forwarding.

It exposes two apps:

- `mqtt-test.pub` → `mosquitto_pub`
- `mqtt-test.sub` → `mosquitto_sub`

## Build & install

```sh
cd test/mqtt-test
snapcraft pack
sudo snap install --dangerous mqtt-test_0.1_amd64.snap
```

Connect the local MQTT socket shared by the agent:

```sh
sudo snap connect mqtt-test:mqtt-socket connect-agent:mqtt-socket
```

## Usage

**Publish over the local Unix socket:**

```sh
sudo snap run mqtt-test.pub \
  --unix /var/snap/mqtt-test/current/mqtt-socket/mqtt.sock \
  -t "test/hello" -m "world"
```

**Subscribe over the local Unix socket:**

```sh
sudo snap run mqtt-test.sub \
  --unix /var/snap/mqtt-test/current/mqtt-socket/mqtt.sock \
  -t "test/#"
```

The agent rewrites the local topic into the global namespace
(`/<account>/<device>/<publisher>/<local-topic>`) before forwarding to the
remote broker.

## Remove

```sh
sudo snap remove mqtt-test
```
