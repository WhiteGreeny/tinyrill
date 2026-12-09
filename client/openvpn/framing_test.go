package openvpn

import (
	"bytes"
	"context"
	"io"
	"math/rand"
	"strings"
	"testing"

	wire "github.com/mythologyli/zju-connect/internal/ovpnwire"
	"github.com/rasky/go-lzo"
)

type packetRecorder struct {
	read, written []byte
}

func TestPingUsesNegotiatedFraming(t *testing.T) {
	for _, framing := range []packetFraming{framingNone, framingLZONo, framingLZOReceive, framingLZO} {
		engine := &packetRecorder{}
		if err := writePing(context.Background(), engine, framing); err != nil {
			t.Fatal(err)
		}
		if framing != framingNone && engine.written[0] != 0xfa {
			t.Fatal("LZO ping missing the uncompressed framing marker")
		}
		packet, err := framing.decode(engine.written)
		if err != nil || !wire.IsPingPacket(packet) {
			t.Fatal("peer would not recognize the ping")
		}
	}
}

func (p *packetRecorder) ReadIPPacket(context.Context) ([]byte, error) {
	if p.read == nil {
		return nil, io.EOF
	}
	packet := p.read
	p.read = nil
	return packet, nil
}
func (p *packetRecorder) WriteIPPacket(_ context.Context, packet []byte) error {
	p.written = append([]byte(nil), packet...)
	return nil
}

func TestL3CompLZONoFraming(t *testing.T) {
	// An IPv4 header: its first byte must follow the 0xfa wire marker.
	packet := []byte{0x45, 0, 0, 20, 0, 0, 0, 0, 64, 6, 0, 0, 10, 0, 0, 1, 10, 0, 0, 2}
	for _, framing := range []packetFraming{framingNone, framingLZONo, framingLZOReceive} {
		c := NewClient(Options{})
		defer c.Close()
		want := append([]byte(nil), packet...)
		if framing != framingNone {
			want = append([]byte{0xfa}, want...)
		}
		engine := &packetRecorder{read: want}
		l := &l3Conn{client: c, engine: engine, framing: framing}
		sent := append([]byte(nil), packet...)
		if n, err := l.Write(sent); err != nil || n != len(packet) || !bytes.Equal(engine.written, want) || !bytes.Equal(sent, packet) {
			t.Fatalf("incorrect wire payload or byte count: n=%d err=%v", n, err)
		}
		buffer := make([]byte, len(packet))
		if n, err := l.Read(buffer); err != nil || n != len(packet) || !bytes.Equal(buffer, packet) {
			t.Fatalf("incorrect decoded IP packet: n=%d err=%v", n, err)
		}
	}
}

func TestL3CompLZONoRejectsCompressedAndMalformedFrames(t *testing.T) {
	for _, packet := range [][]byte{{}, {0xfa}, {0x66, 0, 0}, {0x45, 0, 0}, {0xfb, 0, 0}} {
		c := NewClient(Options{})
		defer c.Close()
		l := &l3Conn{client: c, engine: &packetRecorder{read: packet}, framing: framingLZONo}
		if _, err := l.Read(make([]byte, 1500)); err == nil {
			t.Fatal("invalid or compressed frame reached the IP stack")
		}
		if c.ctx.Err() == nil {
			t.Fatal("invalid framing did not stop the tunnel")
		}
	}
}

func TestPushedCompLZONo(t *testing.T) {
	for _, local := range []packetFraming{framingNone, framingLZONo, framingLZO} {
		framing, err := pushedFraming(local, "PUSH_REPLY,comp-lzo no,ping 1,auth-token SECRET_MARKER", "")
		if err != nil || framing != framingLZOReceive {
			t.Fatal("pushed comp-lzo no not applied")
		}
		framing, err = pushedFraming(local, "PUSH_REPLY,ping 1", "")
		if err != nil || framing != local {
			t.Fatal("absent push changed local framing")
		}
	}
	for _, push := range []string{"comp-lzo SECRET_MARKER", "comp-lzo no extra", "comp-lzo no,compress lz4", "compress stub"} {
		_, err := pushedFraming(framingNone, "PUSH_REPLY,auth-token SECRET_MARKER,"+push, "")
		if err == nil || strings.Contains(err.Error(), "SECRET_MARKER") {
			t.Fatal("unsupported push accepted or leaked control text")
		}
	}
}

func TestLZOCompressedPackets(t *testing.T) {
	packet := bytes.Repeat([]byte{0x45}, 1400)
	compressed := framingLZO.encode(packet)
	if compressed[0] != 0x66 || len(compressed) >= len(packet) {
		t.Fatal("compressible packet was not compressed")
	}
	for _, framing := range []packetFraming{framingLZO, framingLZOReceive} {
		c := NewClient(Options{})
		defer c.Close()
		engine := &packetRecorder{read: compressed}
		l := &l3Conn{client: c, engine: engine, framing: framing}
		buffer := make([]byte, maxIPPacket)
		if n, err := l.Read(buffer); err != nil || !bytes.Equal(buffer[:n], packet) {
			t.Fatalf("compressed input changed: %v", err)
		}
		if n, err := l.Write(packet); err != nil || n != len(packet) {
			t.Fatalf("compressed write failed: %v", err)
		}
		wantMarker := byte(0x66)
		if framing == framingLZOReceive {
			wantMarker = 0xfa
		}
		if engine.written[0] != wantMarker {
			t.Fatal("send compression did not respect policy")
		}
	}
	if _, err := framingLZONo.decode(compressed); err == nil {
		t.Fatal("allow-compression no accepted compressed input")
	}
	incompressible := make([]byte, 1400)
	rand.New(rand.NewSource(42)).Read(incompressible)
	framed := framingLZO.encode(incompressible)
	if framed[0] != 0xfa || !bytes.Equal(framed[1:], incompressible) {
		t.Fatal("ineffective compression did not fall back to uncompressed framing")
	}
}

func TestPushedLZORespectsLocalPolicy(t *testing.T) {
	for _, push := range []string{"comp-lzo", "comp-lzo yes", "comp-lzo adaptive"} {
		for policy, want := range map[string]packetFraming{"": framingLZO, "yes": framingLZO, "asym": framingLZOReceive, "no": framingLZONo} {
			got, err := pushedFraming(framingNone, "PUSH_REPLY,"+push+",auth-token SECRET_MARKER", policy)
			if err != nil || got != want {
				t.Fatalf("push %q policy %q: framing=%d err=%v", push, policy, got, err)
			}
		}
	}
}

func TestLZORejectsMalformedAndOversizedData(t *testing.T) {
	valid := lzo.Compress1X(bytes.Repeat([]byte{0x45}, 1400))
	for i := 0; i < len(valid); i++ {
		if _, err := decodeLZO(valid[:i]); err == nil {
			t.Fatalf("truncated stream accepted at %d", i)
		}
	}
	for _, input := range [][]byte{
		{0x11, 0, 0}, // Empty LZO stream.
		{0, 0, 0},
		bytes.Repeat([]byte{0}, maxIPPacket),
		bytes.Repeat([]byte{0}, maxIPPacket+1),
		lzo.Compress1X(bytes.Repeat([]byte{0x45}, 256*1024)),
	} {
		if _, err := decodeLZO(input); err == nil {
			t.Fatal("invalid or oversized output accepted")
		}
	}
}

func FuzzLZOInput(f *testing.F) {
	f.Add([]byte{0x11, 0, 0})
	f.Add(lzo.Compress1X(bytes.Repeat([]byte{0x45}, 1400)))
	f.Fuzz(func(t *testing.T, data []byte) {
		packet, err := decodeLZO(data)
		if err == nil && (len(packet) == 0 || len(packet) > maxIPPacket) {
			t.Fatal("decompressed packet outside supported bounds")
		}
	})
}
