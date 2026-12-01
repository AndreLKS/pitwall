package protocol

import "fmt"

// Decoder converts raw incoming UDP datagrams from any supported telemetry source
// (native PitWall 64-byte binary, Assetto Corsa Competizione, Automobilista 2, etc.)
// into the canonical TelemetryPacket representation (RF-02).
type Decoder interface {
	Name() string
	Decode(raw []byte, dst *TelemetryPacket) error
}

// NativeBinaryDecoder decodes canonical 64-byte Little-Endian PitWall packets.
type NativeBinaryDecoder struct{}

func (NativeBinaryDecoder) Name() string {
	return "native"
}

func (NativeBinaryDecoder) Decode(raw []byte, dst *TelemetryPacket) error {
	if err := Decode(raw, dst); err != nil {
		return err
	}
	return dst.Validate()
}

// NewDecoder instantiates a registered telemetry decoder by adapter name.
// Supported adapters: "native" (extensible for "acc" and "ams2").
func NewDecoder(adapter string) (Decoder, error) {
	switch adapter {
	case "", "native":
		return NativeBinaryDecoder{}, nil
	case "acc", "ams2":
		return nil, fmt.Errorf("protocol: simulator adapter %q is registered in contract but not yet implemented", adapter)
	default:
		return nil, fmt.Errorf("protocol: unknown decoder adapter %q", adapter)
	}
}
