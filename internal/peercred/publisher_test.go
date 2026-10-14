package peercred_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/canonical/connect-agent/internal/peercred"
	"github.com/canonical/connect-agent/internal/snapdclient"
)

func TestResolvePublisher(t *testing.T) {
	errLookup := errors.New("connection refused")

	testCases := []struct {
		name          string
		id            peercred.Identity
		publisher     snapdclient.SnapPublisher
		findErr       error
		wantPublisher string
		wantErr       error
	}{
		{
			name:          "store snap uses username",
			id:            peercred.Identity{Name: "mysnap", IsSnap: true},
			publisher:     snapdclient.SnapPublisher{ID: "abc", Username: "acme"},
			wantPublisher: "acme",
		},
		{
			name:          "store snap falls back to ID",
			id:            peercred.Identity{Name: "mysnap", IsSnap: true},
			publisher:     snapdclient.SnapPublisher{ID: "abc"},
			wantPublisher: "abc",
		},
		{
			name:          "sideloaded snap named after a publisher maps to local",
			id:            peercred.Identity{Name: "canonical", IsSnap: true},
			wantPublisher: peercred.LocalPublisher,
		},
		{
			name:      "store publisher username local is rejected",
			id:        peercred.Identity{Name: "mysnap", IsSnap: true},
			publisher: snapdclient.SnapPublisher{Username: peercred.LocalPublisher},
			wantErr:   peercred.ErrReservedPublisher,
		},
		{
			name:      "store publisher ID local is rejected",
			id:        peercred.Identity{Name: "mysnap", IsSnap: true},
			publisher: snapdclient.SnapPublisher{ID: peercred.LocalPublisher},
			wantErr:   peercred.ErrReservedPublisher,
		},
		{
			name:          "system service uses unit name without snapd lookup",
			id:            peercred.Identity{Name: "snapd"},
			findErr:       errLookup,
			wantPublisher: "snapd",
		},
		{
			name:    "snapd lookup error is propagated",
			id:      peercred.Identity{Name: "mysnap", IsSnap: true},
			findErr: errLookup,
			wantErr: errLookup,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			findSnap := func(_ context.Context, name string) (*snapdclient.SnapInfo, error) {
				if tc.findErr != nil {
					return nil, tc.findErr
				}
				return &snapdclient.SnapInfo{Name: name, Publisher: tc.publisher}, nil
			}

			got, err := peercred.ResolvePublisher(t.Context(), tc.id, findSnap)

			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPublisher, got)
		})
	}
}
