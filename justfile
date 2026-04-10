# Build the snap package.
pack:
    snapcraft pack

version := `grep '^version:' snap/snapcraft.yaml | sed "s/version: '\\(.*\\)'/\\1/"`

# Install the snap in devmode (no store signing required).
install:
    sudo snap install telemagent_{{version}}_amd64.snap --dangerous

# Connect all required interfaces.
connect:
    sudo snap connect telemagent:system-files
    sudo snap connect telemagent:snapd-control
    sudo snap connect telemagent:system-observe

# Connect a client snap's mqtt-socket plug to telemagent's slot.
connect-client client:
    sudo snap connect {{client}}:mqtt-socket telemagent:mqtt-socket

# Build, install and connect in one step.
snap: pack install connect

# Configure the snap (run after install).
# Usage: just configure mqtt-endpoint=mqtts://broker.example.com:8883 mqtt-email=device@example.com
configure *args:
    sudo snap set telemagent {{args}}

# Show snap service logs (follow mode).
logs:
    snap logs telemagent -f

# Restart the snap service.
restart:
    sudo snap restart telemagent

lint:
    go fmt ./...
    golangci-lint run

run-local:
    sudo mkdir -p /run/telemagent
    sudo env $(grep -v '^#' .env | xargs) go run ./cmd/telemagent/