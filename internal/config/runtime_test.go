package config

import (
	"testing"

	"github.com/icinga/icinga-go-library/types"
	"github.com/icinga/icinga-notifications/internal/testutils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

func TestGetSourceFromCredentials(t *testing.T) {
	t.Parallel()

	hash, err := bcrypt.GenerateFromPassword([]byte("secret"), bcrypt.MinCost)
	require.NoError(t, err)

	srcA := &Source{
		ListenerUsername:     types.MakeString("icingadb"),
		ListenerPasswordHash: types.MakeString(string(hash)),
	}
	srcB := &Source{
		ListenerUsername:     types.MakeString("icinga2"),
		ListenerPasswordHash: types.MakeString(string(hash)),
	}
	srcNoPassword := &Source{ListenerUsername: types.MakeString("no-password")}
	srcNoUser := &Source{ClientCertificateSubject: types.MakeString("CN=icinga-source")}

	logger := testutils.GetTestLogging(t).GetLogger()
	rc := &RuntimeConfig{}
	rc.Sources = map[int64]*Source{
		1: srcA,
		2: srcB,
		3: srcNoPassword,
		4: srcNoUser,
	}

	tests := []struct {
		name     string
		username string
		password string
		want     *Source
	}{
		{
			name:     "KnownUsername1",
			username: "icingadb",
			password: "secret",
			want:     srcA,
		},
		{
			name:     "KnownUsername2",
			username: "icinga2",
			password: "secret",
			want:     srcB,
		},
		{
			name:     "WrongPassword",
			username: "icingadb",
			password: "wrong",
			want:     nil,
		},
		{
			name:     "EmptyPassword",
			username: "icingadb",
			password: "",
			want:     nil,
		},
		{
			name:     "SourceWithoutPassword",
			username: "no-password",
			password: "",
			want:     nil,
		},
		{
			name:     "UnknownUsername",
			username: "unknown",
			password: "secret",
			want:     nil,
		},
		{
			name:     "EmptyUsername",
			username: "",
			password: "secret",
			want:     nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			assert.Same(t, tc.want, rc.GetSourceFromCredentials(tc.username, tc.password, logger))
		})
	}
}
