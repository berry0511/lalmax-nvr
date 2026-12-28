package gb28181

import (
	"errors"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/pion/rtp"
	"github.com/q191201771/lal/pkg/logic"
	"github.com/q191201771/lalmax/gb28181/mediaserver"
	"github.com/stretchr/testify/require"
)

// End at publisher creation, without needing a codec, PS payload or live port.
type restartReceiver struct {
	logic.ILalServer
	mediaserver.IGbObserver
	info      mediaserver.MediaInfo
	published string
}

var errRestartPublished = errors.New("publisher acquired")

func (r *restartReceiver) GetMediaInfoByKey(string) (*mediaserver.MediaInfo, bool) {
	return &r.info, true
}
func (r *restartReceiver) NotifyClose(string)         {}
func (r *restartReceiver) OnRtpPacket(string, string) {}
func (r *restartReceiver) AddCustomizePubSession(name string) (logic.ICustomizePubSessionContext, error) {
	r.published = name
	return nil, errRestartPublished
}

type restartUDP struct {
	net.Conn
	packet []byte
}

func (c *restartUDP) RemoteAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 5064}
}
func (c *restartUDP) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 30000}
}
func (c *restartUDP) Read(p []byte) (int, error) {
	if c.packet == nil {
		return 0, io.EOF
	}
	n := copy(p, c.packet)
	c.packet = nil
	return n, nil
}

func TestRestartOldRTPArrivesBeforeFreshSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nvr.db")
	prior := restartOffers(t, path, false)
	current := restartOffers(t, path, true)
	number := func(s string) uint32 {
		v, err := strconv.ParseUint(s, 10, 32)
		require.NoError(t, err)
		return uint32(v)
	}
	for i, name := range []string{"second", "first"} {
		r := &restartReceiver{info: mediaserver.MediaInfo{StreamName: name, Ssrc: number(current[i])}}
		server := &mediaserver.GB28181MediaServer{}
		deliver := func(id string) error {
			side, peer := net.Pipe()
			defer peer.Close()
			pkt := rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, SSRC: number(id)}}
			data, err := pkt.Marshal()
			require.NoError(t, err)
			c := mediaserver.NewConn(&restartUDP{side, data}, r, r)
			c.SetKey("udp" + strconv.Itoa(30000+i))
			c.SetPreferMediaKeyLookup(true)
			c.SetMediaServer(server)
			return c.Serve()
		}
		require.ErrorIs(t, deliver(prior[i]), io.EOF)
		require.Empty(t, r.published)
		require.ErrorIs(t, deliver(current[i]), errRestartPublished)
		require.Equal(t, name, r.published)
	}
}
