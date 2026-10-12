# Build the snap package.
pack:
    snapcraft pack

version := `grep '^version:' snap/snapcraft.yaml | sed "s/version: '\\(.*\\)'/\\1/"`
account_id := "grfdXIiz3T5sFqCHdhL7a3hX6Fi9ANrF"
account_key := "mJei9DeH8QLQVuKPzeezAAL3eqUywFSgFUhMg2u_7VEgSPts7z_itfk3CNZ4LIwo"

# Install the snap in devmode (no store signing required).
install:
    sudo snap install connect-agent_{{version}}_amd64.snap --dangerous

# Connect all required interfaces.
connect:
    sudo snap connect connect-agent:var-lib-snapd-state-json
    sudo snap connect connect-agent:snapd-control
    sudo snap connect connect-agent:system-observe
    sudo snap connect connect-agent:connect-agent-mqtt-admin
    sudo snap connect connect-agent:connect-agent-gateway-admin

# Acknowledge ConfDB assertions from the Store.
ack-confdb:
    snap known --remote account account-id={{account_id}} > /tmp/account.assert
    sudo snap ack /tmp/account.assert
    snap known --remote account-key public-key-sha3-384={{account_key}} > /tmp/account-key.assert
    sudo snap ack /tmp/account-key.assert
    snap known confdb-schema --remote account-id={{account_id}} name=connect-agent > /tmp/connect-agent-confdb-schema.assert
    sudo snap ack /tmp/connect-agent-confdb-schema.assert

# Connect a client snap's mqtt-socket plug to connect-agent's slot.
connect-client client:
    sudo snap connect {{client}}:mqtt-socket connect-agent:mqtt-socket

# Build, install and connect in one step.
snap: pack install connect

# Configure connect-agent MQTT settings via ConfDB.
# Usage: just configure-mqtt endpoint=mqtts://broker.example.com:8883 email=device@example.com
configure-mqtt *args:
    sudo snap set {{account_id}}/connect-agent/mqtt-admin {{args}}

# Configure connect-agent gateway settings via ConfDB.
# Usage: just configure-gateway server-address=https://pouch.example.com
configure-gateway *args:
    sudo snap set {{account_id}}/connect-agent/gateway-admin {{args}}

# Show snap service logs (follow mode).
logs:
    snap logs connect-agent -f

# Restart the snap service.
restart:
    sudo snap restart connect-agent

lint:
    go fmt ./...
    golangci-lint run

run-local:
    sudo mkdir -p /run/connect-agent
    sudo env $(grep -v '^#' .env | xargs) go run ./cmd/connect-agent/