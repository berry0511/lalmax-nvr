package storage

import (
	"context"
	"fmt"
	"strconv"
)

// NextGB28181SSRC reserves the four-digit suffix before the RTP listener
// opens. A process crash can waste an ID, but cannot rewind the cursor.
// Older builds used only 0000..8999; start outside that range on upgrade.
func (d *DB) NextGB28181SSRC(ctx context.Context) (int, error) {
	const key = "gb28181_ssrc_cursor"
	if _, err := d.execContext(ctx, "INSERT OR IGNORE INTO schema_meta (key,value) VALUES (?,?)", key, "8999"); err != nil {
		return 0, err
	}
	for {
		var raw string
		if err := d.queryRowContext(ctx, "SELECT value FROM schema_meta WHERE key=?", key).Scan(&raw); err != nil {
			return 0, err
		}
		last, err := strconv.Atoi(raw)
		if err != nil || last < 0 || last > 9999 {
			return 0, fmt.Errorf("invalid GB28181 SSRC cursor")
		}
		next := last%9999 + 1
		// CAS across concurrent INVITEs and independent connections. Do not
		// hold a transaction open during SIP signaling or network I/O.
		result, err := d.execContext(ctx, "UPDATE schema_meta SET value=? WHERE key=? AND value=?", strconv.Itoa(next), key, raw)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return 0, err
		}
		if n == 1 {
			return next, nil
		}
	}
}
