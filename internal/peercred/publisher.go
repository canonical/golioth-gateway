package peercred

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/canonical/connect-agent/internal/snapdclient"
)

// LocalPublisher is the reserved publisher segment assigned to every sideloaded
// (--dangerous/devmode) snap, which has no store publisher.
const LocalPublisher = "local"

// ErrReservedPublisher is returned by ResolvePublisher when a store snap's
// publisher resolves to the reserved LocalPublisher namespace.
var ErrReservedPublisher = errors.New("store publisher uses the reserved local namespace")

// ResolvePublisher maps a caller identity to the publisher segment used in the
// global topic namespace. It is the single source of truth for both the MQTT and HTTP paths.
func ResolvePublisher(ctx context.Context, id Identity, findSnap func(ctx context.Context, name string) (*snapdclient.SnapInfo, error)) (string, error) {
	if !id.IsSnap {
		return id.Name, nil
	}

	info, err := findSnap(ctx, id.Name)
	if err != nil {
		return "", fmt.Errorf("failed to verify snap %q: %w", id.Name, err)
	}

	switch publisher := cmp.Or(info.Publisher.Username, info.Publisher.ID); publisher {
	case "":
		return LocalPublisher, nil
	case LocalPublisher:
		return "", fmt.Errorf("cannot authenticate snap %q: %w", id.Name, ErrReservedPublisher)
	default:
		return publisher, nil
	}
}
