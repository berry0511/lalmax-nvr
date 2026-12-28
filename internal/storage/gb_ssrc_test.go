package storage

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGBSSRCCursor(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db")
	db, err := New(path)
	require.NoError(t, err)
	defer db.Close()
	require.NoError(t, db.Init(ctx))
	peer, err := New(path)
	require.NoError(t, err)
	defer peer.Close()
	var wg sync.WaitGroup
	const count = 24
	results := make([]int, count)
	errs := make([]error, count)
	for i := range count {
		wg.Go(func() { results[i], errs[i] = []*DB{db, peer}[i%2].NextGB28181SSRC(ctx) })
	}
	wg.Wait()
	seen := map[int]bool{}
	for i, v := range results {
		require.NoError(t, errs[i])
		require.False(t, seen[v])
		seen[v] = true
		require.GreaterOrEqual(t, v, 9000)
		require.Less(t, v, 9000+count)
	}
	const update = "UPDATE schema_meta SET value=? WHERE key='gb28181_ssrc_cursor'"
	_, err = db.execContext(ctx, update, "9999")
	require.NoError(t, err)
	id, err := peer.NextGB28181SSRC(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, id)
	_, err = db.execContext(ctx, update, "not an integer")
	require.NoError(t, err)
	_, err = peer.NextGB28181SSRC(ctx)
	require.Error(t, err)
}
