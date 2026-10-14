package httpserver

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/canonical/connect-agent/internal/peercred"
	"github.com/canonical/connect-agent/internal/snapdclient"
)

func newTestSnapIdentifier(id peercred.Identity, info *snapdclient.SnapInfo, findErr error) *snapIdentifier {
	return &snapIdentifier{
		connOwner: func(string) (int32, uint32, error) { return 1234, 1000, nil },
		owner:     func(int32) (peercred.Identity, error) { return id, nil },
		findSnap: func(context.Context, string) (*snapdclient.SnapInfo, error) {
			if findErr != nil {
				return nil, findErr
			}
			return info, nil
		},
	}
}

func TestSnapIdentifierIdentify(t *testing.T) {
	testCases := []struct {
		name          string
		id            peercred.Identity
		info          *snapdclient.SnapInfo
		findErr       error
		wantPublisher string
		wantErr       error
	}{
		{
			name:          "store snap uses publisher username",
			id:            peercred.Identity{Name: "mysnap", IsSnap: true},
			info:          &snapdclient.SnapInfo{Name: "mysnap", Publisher: snapdclient.SnapPublisher{ID: "abc", Username: "acme"}},
			wantPublisher: "acme",
		},
		{
			name:          "store snap falls back to publisher ID",
			id:            peercred.Identity{Name: "mysnap", IsSnap: true},
			info:          &snapdclient.SnapInfo{Name: "mysnap", Publisher: snapdclient.SnapPublisher{ID: "abc"}},
			wantPublisher: "abc",
		},
		{
			name:          "sideloaded snap named after a publisher uses reserved local namespace",
			id:            peercred.Identity{Name: "canonical", IsSnap: true},
			info:          &snapdclient.SnapInfo{Name: "canonical"},
			wantPublisher: peercred.LocalPublisher,
		},
		{
			name:    "store snap claiming reserved local namespace is rejected",
			id:      peercred.Identity{Name: "mysnap", IsSnap: true},
			info:    &snapdclient.SnapInfo{Name: "mysnap", Publisher: snapdclient.SnapPublisher{Username: peercred.LocalPublisher}},
			wantErr: peercred.ErrReservedPublisher,
		},
		{
			name:          "allow-listed system service uses unit name",
			id:            peercred.Identity{Name: "snapd", IsSnap: false},
			wantPublisher: "snapd",
		},
		{
			name:    "snapd lookup failure",
			id:      peercred.Identity{Name: "mysnap", IsSnap: true},
			findErr: errors.New("connection refused"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestSnapIdentifier(tc.id, tc.info, tc.findErr)

			publisher, err := s.identify(t.Context(), "127.0.0.1:5555")

			if tc.wantPublisher == "" {
				require.Error(t, err)
				if tc.wantErr != nil {
					assert.ErrorIs(t, err, tc.wantErr)
				}
				assert.Empty(t, publisher)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantPublisher, publisher)
		})
	}
}
