package bluez

import (
	"context"
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"
)

// agent implements the org.bluez.Agent1 D-Bus interface. BlueZ calls methods
// on this object during pairing to request passkey confirmation.
type agent struct {
	adapter *Adapter
}

// RequestConfirmation is called by BlueZ during numeric comparison pairing.
// It calls the adapter's passkey handler to decide whether to confirm.
func (a *agent) RequestConfirmation(device dbus.ObjectPath, passkey uint32) *dbus.Error {
	if a.adapter.passkey == nil {
		return dbus.NewError(bluezErrorRejected, nil)
	}

	dev := &Device{
		obj: a.adapter.conn.Object(bluezService, device),
	}

	// BlueZ invokes this during pairing on the D-Bus dispatch thread; bound the
	// property read so a hung BlueZ cannot stall pairing indefinitely.
	gctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	props := make(map[string]dbus.Variant)
	_ = dev.obj.CallWithContext(gctx, methodGetAll, 0, bluezDevice).Store(&props)
	dev.props = props

	if !a.adapter.passkey(dev, passkey) {
		return dbus.NewError(bluezErrorRejected, nil)
	}

	return nil
}

// RequestPasskey is called by BlueZ when a passkey entry is required.
// This gateway only supports numeric comparison; reject other pairing methods.
func (a *agent) RequestPasskey(device dbus.ObjectPath) (uint32, *dbus.Error) {
	return 0, dbus.NewError(bluezErrorRejected, nil)
}

// DisplayPasskey is called by BlueZ to display a passkey during pairing.
func (a *agent) DisplayPasskey(device dbus.ObjectPath, passkey uint32, entered uint16) *dbus.Error {
	return nil
}

// RequestPinCode is called by BlueZ when a PIN code is required.
// This gateway only supports numeric comparison; reject other pairing methods.
func (a *agent) RequestPinCode(device dbus.ObjectPath) (string, *dbus.Error) {
	return "", dbus.NewError(bluezErrorRejected, nil)
}

// DisplayPinCode is called by BlueZ to display a PIN code during pairing.
func (a *agent) DisplayPinCode(device dbus.ObjectPath, pincode string) *dbus.Error {
	return nil
}

// AuthorizeService is called by BlueZ to authorize a service connection.
// Reject — service authorization is not required for this gateway.
func (a *agent) AuthorizeService(device dbus.ObjectPath, uuid string) *dbus.Error {
	return dbus.NewError(bluezErrorRejected, nil)
}

// Release is called by BlueZ when the agent is unregistered.
func (a *agent) Release() *dbus.Error {
	return nil
}

// Cancel is called by BlueZ when a pairing request is cancelled.
func (a *agent) Cancel() *dbus.Error {
	return nil
}

// registerAgent exports the agent object on D-Bus and registers it with BlueZ.
func (a *Adapter) registerAgent(ctx context.Context) error {
	ag := &agent{adapter: a}

	if err := a.conn.ExportAll(ag, agentPath, bluezAgent); err != nil {
		return fmt.Errorf("exporting agent: %w", err)
	}

	agentManager := a.conn.Object(bluezService, "/org/bluez")
	if err := agentManager.CallWithContext(ctx, methodRegisterAgent, 0, agentPath, agentCapability).Err; err != nil {
		return fmt.Errorf("registering agent: %w", err)
	}

	if err := agentManager.CallWithContext(ctx, methodRequestDefault, 0, agentPath).Err; err != nil {
		return fmt.Errorf("setting default agent: %w", err)
	}

	return nil
}
