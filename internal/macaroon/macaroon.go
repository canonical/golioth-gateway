// Package macaroon reads device identity and the session macaroon directly
// from snapd's state.json file. This requires the snap to have the
// system-files interface with read access to /var/lib/snapd/state.json.
package macaroon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// DefaultStatePath is the default location of snapd's state file.
const DefaultStatePath = "/var/lib/snapd/state.json"

// DeviceState holds the device identity and session macaroon read from
// snapd's state.json file.
type DeviceState struct {
	Brand    string `json:"brand"`
	Model    string `json:"model"`
	Serial   string `json:"serial"`
	Macaroon string `json:"session-macaroon"`
}

// stateData represents the subset of state.json we need to parse.
type stateData struct {
	Data struct {
		Auth struct {
			Device DeviceState `json:"device"`
		} `json:"auth"`
	} `json:"data"`
}

// ID returns the composite device identifier (serial.model.brand).
func (d DeviceState) ID() string {
	return d.Serial + "." + d.Model + "." + d.Brand
}

// ReadDeviceState reads the device identity and session macaroon from
// snapd's state.json at the given path. If path is empty, DefaultStatePath
// is used.
func ReadDeviceState(path string) (DeviceState, error) {
	if path == "" {
		path = DefaultStatePath
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return DeviceState{}, fmt.Errorf("reading state file %s: %w", path, err)
	}

	var state stateData
	if err := json.Unmarshal(data, &state); err != nil {
		return DeviceState{}, fmt.Errorf("parsing state file: %w", err)
	}

	device := state.Data.Auth.Device
	if device.Macaroon == "" {
		return DeviceState{}, errors.New("no device session macaroon found in state file")
	}
	if device.Serial == "" || device.Model == "" || device.Brand == "" {
		return DeviceState{}, errors.New("incomplete device identity in state file")
	}

	return device, nil
}
