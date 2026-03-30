// Package macaroon reads the device session macaroon directly from snapd's
// state.json file. This requires the snap to have the system-files interface
// with read access to /var/lib/snapd/state.json.
package macaroon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
)

// DefaultStatePath is the default location of snapd's state file.
const DefaultStatePath = "/var/lib/snapd/state.json"

// stateData represents the subset of state.json we need to parse.
type stateData struct {
	Data struct {
		Auth struct {
			Device struct {
				SessionMacaroon string `json:"session-macaroon"`
			} `json:"device"`
		} `json:"auth"`
	} `json:"data"`
}

// ReadDeviceSessionMacaroon reads the device session macaroon from snapd's
// state.json at the given path. If path is empty, DefaultStatePath is used.
//
// The state.json file has the structure:
//
//	{ "data": { "auth": { "device": { "session-macaroon": "<token>" } } } }
func ReadDeviceSessionMacaroon(path string) (string, error) {
	if path == "" {
		path = DefaultStatePath
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("reading state file %s: %w", path, err)
	}

	var state stateData
	if err := json.Unmarshal(data, &state); err != nil {
		return "", fmt.Errorf("parsing state file: %w", err)
	}

	macaroon := state.Data.Auth.Device.SessionMacaroon
	if macaroon == "" {
		return "", errors.New("no device session macaroon found in state file")
	}

	return macaroon, nil
}
