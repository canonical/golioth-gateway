# Build the snap package.
pack:
    snapcraft pack

version := `grep '^version:' snap/snapcraft.yaml | sed "s/version: '\\(.*\\)'/\\1/"`
account_id := "grfdXIiz3T5sFqCHdhL7a3hX6Fi9ANrF"
account_key := "mJei9DeH8QLQVuKPzeezAAL3eqUywFSgFUhMg2u_7VEgSPts7z_itfk3CNZ4LIwo"

# Install the snap in devmode (no store signing required).
install:
    sudo snap install golioth-gateway_{{version}}_amd64.snap --dangerous

# Connect all required interfaces.
connect:
    sudo snap connect golioth-gateway:bluez
    sudo snap connect golioth-gateway:golioth-gateway-admin

# Acknowledge ConfDB assertions from the Store.
ack-confdb:
    snap known --remote account account-id={{account_id}} > /tmp/account.assert
    sudo snap ack /tmp/account.assert
    snap known --remote account-key public-key-sha3-384={{account_key}} > /tmp/account-key.assert
    sudo snap ack /tmp/account-key.assert
    snap known confdb-schema --remote account-id={{account_id}} name=golioth-gateway > /tmp/golioth-gateway-confdb-schema.assert
    sudo snap ack /tmp/golioth-gateway-confdb-schema.assert

# Build, install and connect in one step.
snap: pack install connect

# Configure gateway settings via ConfDB.
# Usage: just configure-gateway server-address=https://pouch.example.com
configure-gateway *args:
    sudo snap set {{account_id}}/golioth-gateway/gateway-admin {{args}}

# Show snap service logs (follow mode).
logs:
    snap logs golioth-gateway -f

# Restart the snap service.
restart:
    sudo snap restart golioth-gateway

lint:
    go fmt ./...
    golangci-lint run
