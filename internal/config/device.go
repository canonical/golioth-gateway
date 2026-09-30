package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// defaultStatePath is the default location of snapd's state file.
var defaultStatePath = "/var/lib/snapd/state.json"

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

// validate checks that all required device fields are present.
func (d DeviceState) validate() error {
	if d.Macaroon == "" {
		return errors.New("no device session macaroon found in state file")
	}
	if d.Serial == "" || d.Model == "" || d.Brand == "" {
		return errors.New("incomplete device identity in state file")
	}
	return nil
}

// readDeviceState reads the device identity and session macaroon from
// snapd's state.json at the given path. If path is empty, defaultStatePath
// is used.
func readDeviceState(path string) (DeviceState, error) {
	if path == "" {
		path = defaultStatePath
	}

	data, err := os.ReadFile(path) // #nosec G304
	if err != nil {
		return DeviceState{}, fmt.Errorf("reading state file %s: %w", path, err)
	}

	var state stateData
	if err := json.Unmarshal(data, &state); err != nil {
		return DeviceState{}, fmt.Errorf("parsing state file: %w", err)
	}

	device := state.Data.Auth.Device
	if err := device.validate(); err != nil {
		return DeviceState{}, err
	}

	return device, nil
}
