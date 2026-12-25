//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type aiToolsSettingRepo struct {
	*settingPublicRepoStub
}

func (r *aiToolsSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if value, ok := r.values[key]; ok {
		return value, nil
	}
	return "", ErrSettingNotFound
}

func TestSettingService_AIToolsEnabled(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want bool
	}{
		{name: "missing defaults enabled", raw: "", want: true},
		{name: "explicit true", raw: "true", want: true},
		{name: "explicit false", raw: "false", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{}
			if tc.raw != "" {
				values[SettingKeyAIToolsEnabled] = tc.raw
			}
			repo := &aiToolsSettingRepo{settingPublicRepoStub: &settingPublicRepoStub{values: values}}
			svc := NewSettingService(repo, &config.Config{})

			enabled, err := svc.IsAIToolsEnabled(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, enabled)

			public, err := svc.GetPublicSettings(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, public.AIToolsEnabled)
		})
	}
}

func TestAIToolsEnabled_PersistsToDB(t *testing.T) {
	repo := &bmUpdateRepoStub{}
	svc := NewSettingService(repo, &config.Config{})

	err := svc.UpdateSettings(context.Background(), &SystemSettings{AIToolsEnabled: true})
	require.NoError(t, err)

	val, ok := repo.updates[SettingKeyAIToolsEnabled]
	require.True(t, ok, "updates map should include SettingKeyAIToolsEnabled")
	require.Equal(t, "true", val)
}
