package ble

import "github.com/canonical/golioth-gateway/internal/bluez"

// Pouch GATT service and characteristic UUIDs.
const (
	serviceUUID    bluez.UUID = "0000fc49-0000-1000-8000-00805f9b34fb"
	serverCertUUID bluez.UUID = "89a316ae-89b7-4ef6-b1d3-5c9a6e27d276"
	uplinkUUID     bluez.UUID = "89a316ae-89b7-4ef6-b1d3-5c9a6e27d273"
	downlinkUUID   bluez.UUID = "89a316ae-89b7-4ef6-b1d3-5c9a6e27d274"
	infoUUID       bluez.UUID = "89a316ae-89b7-4ef6-b1d3-5c9a6e27d275"
	deviceCertUUID bluez.UUID = "89a316ae-89b7-4ef6-b1d3-5c9a6e27d277"
)
