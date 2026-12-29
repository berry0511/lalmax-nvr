package storage

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestCatalogNameSyncProtectsAliasesAndOtherDevices(t *testing.T) {
	db := newCatalogTestDB(t)
	ctx := context.Background()
	update := func(id, name string) {
		t.Helper()
		require.NoError(t, db.BatchUpsertChannels(ctx, id, []GB28181ChannelRow{{DeviceID: id, ChannelID: "camera", Name: name}}))
	}
	camera := func(id, name string) {
		t.Helper()
		require.NoError(t, db.UpsertCamera(ctx, id+":camera", name, "gb28181", "h264", "", "", "", true, "", "", ""))
	}
	check := func(id, name string) {
		t.Helper()
		row, err := db.GetCamera(ctx, id+":camera")
		require.NoError(t, err)
		require.NotNil(t, row)
		require.Equal(t, name, row.Name)
	}
	for _, id := range []string{"06", "07"} {
		require.NoError(t, db.UpsertGB28181Device(ctx, &GB28181DeviceRow{DeviceID: id}))
		update(id, "短")
		camera(id, "短")
	}
	update("06", "长")
	check("06", "长")
	check("07", "短")
	camera("06", "平台别名")
	update("06", "长焦")
	check("06", "平台别名")
	for _, pair := range [][2]string{{"旧别名", "长焦"}, {"平台别名", "旧目录"}} {
		ok, err := db.AdoptGB28181ChannelName(ctx, "06", "camera", pair[0], pair[1])
		require.NoError(t, err)
		require.False(t, ok)
	}
	ok, err := db.AdoptGB28181ChannelName(ctx, "06", "camera", "平台别名", "长焦")
	require.NoError(t, err)
	require.True(t, ok)
	update("06", "桥西长焦")
	check("06", "桥西长焦")
	check("07", "短")
}
