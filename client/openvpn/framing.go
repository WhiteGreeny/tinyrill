package openvpn

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/rasky/go-lzo"
)

// OpenVPN's PING_STRING is carried through the same compression/framing path
// as ordinary data. The wire engine's WritePing bypasses that path.
const pingPayload = "\x2a\x18\x7b\xf3\x64\x1e\xb4\xcb\x07\xed\x2d\x0a\x98\x1f\xc7\x48"

func writePing(ctx context.Context, engine ipPacketIO, framing packetFraming) error {
	return engine.WriteIPPacket(ctx, framing.encode([]byte(pingPayload)))
}

type packetFraming uint8

const (
	framingNone packetFraming = iota
	framingLZONo
	framingLZOReceive
	framingLZO
	lzoUncompressed = 0xfa
	lzoCompressed   = 0x66
	maxIPPacket     = 1500
)

// Every LZO mode accepts the same framing. A sender uses the uncompressed
// marker whenever compression is disabled or would not make a packet smaller.
func (f packetFraming) encode(packet []byte) []byte {
	if f != framingNone {
		if f == framingLZO {
			compressed := lzo.Compress1X(packet)
			if len(compressed) < len(packet) {
				return append([]byte{lzoCompressed}, compressed...)
			}
		}
		framed := make([]byte, len(packet)+1)
		framed[0] = lzoUncompressed
		copy(framed[1:], packet)
		return framed
	}
	return packet
}

func (f packetFraming) decode(packet []byte) ([]byte, error) {
	if f == framingNone {
		return packet, nil
	}
	if len(packet) < 2 {
		return nil, errors.New("OpenVPN received an empty comp-lzo frame")
	}
	if packet[0] == lzoCompressed {
		if f == framingLZONo {
			return nil, errors.New("OpenVPN peer sent compressed LZO data despite allow-compression no")
		}
		return decodeLZO(packet[1:])
	}
	if packet[0] != lzoUncompressed {
		return nil, errors.New("OpenVPN received an invalid comp-lzo frame")
	}
	return packet[1:], nil
}

// The decoder's output-size argument is an allocation hint, not a limit.
// Bound its input to one tunnel packet (which also bounds LZO expansion),
// reject output above our supported MTU, and contain malformed-stream panics.
func decodeLZO(input []byte) (packet []byte, err error) {
	invalid := errors.New("OpenVPN received invalid or oversized LZO data")
	if len(input) == 0 || len(input) > maxIPPacket {
		return nil, invalid
	}
	defer func() {
		if recover() != nil {
			packet, err = nil, invalid
		}
	}()
	packet, err = lzo.Decompress1X(bytes.NewReader(input), len(input), maxIPPacket)
	if err != nil || len(packet) > maxIPPacket || len(packet) == 0 {
		return nil, invalid
	}
	return packet, nil
}

func compLZOFraming(args []string) (packetFraming, error) {
	if len(args) == 0 {
		return framingLZO, nil // OpenVPN defaults to adaptive.
	}
	if len(args) == 1 {
		switch args[0] {
		case "no":
			return framingLZOReceive, nil
		case "yes", "adaptive":
			return framingLZO, nil
		}
	}
	return framingNone, errors.New("comp-lzo accepts no argument, no, yes, or adaptive")
}

func (f packetFraming) withPolicy(policy string) packetFraming {
	if f == framingNone {
		return f
	}
	switch policy {
	case "no":
		return framingLZONo
	case "asym":
		return framingLZOReceive
	}
	return f
}

// PUSH_REPLY may contain credentials, so diagnostics must never include raw
// options or their arguments. A supported push overrides the local framing.
func pushedFraming(local packetFraming, raw, policy string) (packetFraming, error) {
	for _, option := range strings.Split(raw, ",") {
		fields := strings.Fields(option)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "comp-lzo":
			framing, err := compLZOFraming(fields[1:])
			if err != nil {
				return framingNone, errors.New("OpenVPN server sent an invalid comp-lzo option")
			}
			local = framing
		case "compress":
			return framingNone, errors.New("OpenVPN server requires unsupported compress framing")
		}
	}
	return local.withPolicy(policy), nil
}
