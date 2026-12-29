package gb28181

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/stretchr/testify/require"
)

func TestCatalogRefreshAndPaging(t *testing.T) {
	const id = "34020000001320000091"
	repo := newFakeDeviceRepo()
	store := NewDeviceStore(repo, NewWSHub())
	dev := &Device{DeviceID: id, IsOnline: true, Address: "127.0.0.1:5060", Transport: "UDP"}
	store.Store(id, dev)
	var g *GB28181API
	client, _ := newTestSIPClient(t, func(req *sip.Request) []*sip.Response {
		var header struct {
			SN int `xml:"SN"`
		}
		require.NoError(t, xmlUnmarshal(req.Body(), &header))
		require.Positive(t, header.SN)
		page := func(channel string) {
			g.handleCatalogResponse(id, []byte(fmt.Sprintf(`<Response><CmdType>Catalog</CmdType><SN>%d</SN><DeviceID>%s</DeviceID><SumNum>2</SumNum><DeviceList Num="1"><Item><DeviceID>%s</DeviceID><Name>New</Name><Status>ON</Status></Item></DeviceList></Response>`, header.SN, id, channel)))
		}
		page("34020000001320000001")
		page("34020000001320000001")
		_, ok := dev.GetChannel("34020000001320000001")
		require.False(t, ok)
		page("34020000001320000002")
		return []*sip.Response{okResponse(req)}
	})
	g = NewGB28181API(&Config{ID: "34020000002000000001"}, store, client, nil)
	srv := &Server{gb: g}
	count, err := srv.RefreshCatalog(context.Background(), id)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	ch, ok := dev.GetChannel("34020000001320000001")
	require.True(t, ok)
	require.Equal(t, "New", ch.Name)
	_, busy := g.catalogRefresh.Load(id)
	require.False(t, busy)
}

func TestCatalogRefreshDoesNotAcceptAckOrOtherSN(t *testing.T) {
	const id = "34020000001320000091"
	store := NewDeviceStore(newFakeDeviceRepo(), NewWSHub())
	store.Store(id, &Device{DeviceID: id, IsOnline: true, Address: "127.0.0.1:5060", Transport: "UDP"})
	var g *GB28181API
	client, _ := newTestSIPClient(t, func(req *sip.Request) []*sip.Response {
		g.handleCatalogResponse(id, validCatalogBody(id)) // SN 9 is not our query
		return []*sip.Response{okResponse(req)}
	})
	g = NewGB28181API(&Config{ID: "34020000002000000001"}, store, client, nil)
	srv := &Server{gb: g}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	_, err := srv.RefreshCatalog(ctx, id)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	_, busy := g.catalogRefresh.Load(id)
	require.False(t, busy)
}

func TestCatalogDueRequiresRegistrationAndRateLimits(t *testing.T) {
	now := time.Now()
	d := Device{IsOnline: true, Transport: "UDP"}
	require.False(t, d.catalogDue(now))
	d.LastRegisterAt = now
	require.False(t, d.catalogDue(now.Add(4*time.Minute)))
	require.True(t, d.catalogDue(now.Add(5*time.Minute)))
	require.False(t, d.catalogDue(now.Add(6*time.Minute)))
	d.IsOnline = false
	require.False(t, d.catalogDue(now.Add(11*time.Minute)))
}
