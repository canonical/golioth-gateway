# Build the snap package.
pack:
    snapcraft pack

version := `grep '^version:' snap/snapcraft.yaml | sed "s/version: '\\(.*\\)'/\\1/"`

# Install the snap in devmode (no store signing required).
install:
    sudo snap install connect-agent_{{version}}_amd64.snap --dangerous

# Connect all required interfaces.
connect:
    sudo snap connect connect-agent:var-lib-snapd-state-json
    sudo snap connect connect-agent:snapd-control
    sudo snap connect connect-agent:system-observe

# Connect a client snap's mqtt-socket plug to connect-agent's slot.
connect-client client:
    sudo snap connect {{client}}:mqtt-socket connect-agent:mqtt-socket

# Build, install and connect in one step.
snap: pack install connect

# Configure the snap (run after install).
# Usage: just configure mqtt-endpoint=mqtts://broker.example.com:8883 mqtt-email=device@example.com
configure *args:
    sudo snap set connect-agent {{args}}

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