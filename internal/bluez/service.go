package bluez

import (
	"context"
	"fmt"
	"strings"

	"github.com/godbus/dbus/v5"
)

// Service represents a GATT service on a remote peripheral.
type Service struct {
	adapter  *Adapter
	dbusConn *dbus.Conn
	path     dbus.ObjectPath
	props    map[string]dbus.Variant
}

// UUID returns the UUID of the service.
func (s *Service) UUID() UUID {
	uuid, _ := s.props["UUID"].Value().(string)
	return UUID(uuid)
}

// DiscoverCharacteristics discovers all characteristics belonging to this service.
func (s *Service) DiscoverCharacteristics(ctx context.Context) ([]*Characteristic, error) {
	obj := s.dbusConn.Object(bluezService, "/")
	result := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant)

	if err := obj.CallWithContext(ctx, methodGetManagedObjects, 0).Store(&result); err != nil {
		return nil, fmt.Errorf("getting managed objects: %w", err)
	}

	var chars []*Characteristic
	for path, interfaces := range result {
		props, ok := interfaces[bluezGattCharacteristic]
		if !ok {
			continue
		}

		// Only include characteristics whose path is under this service's path.
		if !strings.HasPrefix(string(path), string(s.path)+"/") {
			continue
		}

		chars = append(chars, &Characteristic{
			adapter:  s.adapter,
			dbusConn: s.dbusConn,
			obj:      s.dbusConn.Object(bluezService, path),
			path:     path,
			props:    props,
		})
	}

	return chars, nil
}
