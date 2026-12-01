package protocol

import (
	"encoding/binary"
	"errors"
	"math"
	"strconv"
)

const (
	// PacketSize is the exact wire size (in bytes) of a native PitWall UDP telemetry packet (1 CPU cache line).
	PacketSize = 64

	// ProtocolVersion is stored in Reserved[0] when encoded by native senders.
	ProtocolVersion uint8 = 1

	// Source identifiers packed into the lower 4 bits of Flags.
	FlagSourceMask uint8 = 0x0F
	SourceReplayer uint8 = 0x00
	SourceACC      uint8 = 0x01
	SourceAMS2     uint8 = 0x02

	// Telemetry status flags packed into the upper 4 bits of Flags.
	FlagInPitLane uint8 = 1 << 4
	FlagDRSActive uint8 = 1 << 5
)

var (
	// ErrInvalidPacketSize is returned when an input/output buffer is smaller than PacketSize.
	ErrInvalidPacketSize = errors.New("protocol: buffer too small for 64-byte telemetry packet")
	// ErrInvalidTelemetry is returned when decoded field values fall outside valid physical bounds.
	ErrInvalidTelemetry = errors.New("protocol: telemetry values out of valid range")
)

// TelemetryPacket represents a single telemetry sample in a fixed 64-byte
// Little-Endian binary layout with natural field alignment (zero Go struct padding).
//
// Wire Layout (64 bytes):
//
//	Offset  Size  Field
//	 0.. 7     8  SessionTimestampMs (uint64)  - Session timestamp in milliseconds
//	 8.. 9     2  CarID              (uint16)  - Car number / identifier
//	10..11     2  LapNumber          (uint16)  - Current lap number
//	12..15     4  LapDistanceMeters  (float32) - Distance covered in current lap (m)
//	16..19     4  SpeedKmh           (float32) - Vehicle speed (km/h)
//	20..21     2  RPM                (uint16)  - Engine RPM
//	22         1  Gear               (int8)    - Gear (-1 = R, 0 = N, 1..8)
//	23         1  Throttle           (uint8)   - Throttle percentage (0..100)
//	24         1  Brake              (uint8)   - Brake percentage (0..100)
//	25         1  Flags              (uint8)   - Source ID (bits 0..3) & status flags (bits 4..7)
//	26..27     2  Reserved           ([2]byte) - Reserved[0]=ProtocolVersion, Reserved[1]=future
//	28..31     4  SteeringAngle      (float32) - Steering wheel angle (rad)
//	32..35     4  TireTempFL         (float32) - Front-left tire temperature (°C)
//	36..39     4  TireTempFR         (float32) - Front-right tire temperature (°C)
//	40..43     4  TireTempRL         (float32) - Rear-left tire temperature (°C)
//	44..47     4  TireTempRR         (float32) - Rear-right tire temperature (°C)
//	48..51     4  PosX               (float32) - Track X coordinate (m)
//	52..55     4  PosY               (float32) - Track Y coordinate (m)
//	56..63     8  Padding            ([8]byte) - Future expansion
type TelemetryPacket struct {
	SessionTimestampMs uint64
	CarID              uint16
	LapNumber          uint16
	LapDistanceMeters  float32
	SpeedKmh           float32
	RPM                uint16
	Gear               int8
	Throttle           uint8
	Brake              uint8
	Flags              uint8
	Reserved           [2]byte
	SteeringAngle      float32
	TireTempFL         float32
	TireTempFR         float32
	TireTempRL         float32
	TireTempRR         float32
	PosX               float32
	PosY               float32
	Padding            [8]byte
}

// Encode serializes p into dst in Little-Endian format with zero heap allocations.
func (p *TelemetryPacket) Encode(dst []byte) error {
	if len(dst) < PacketSize {
		return ErrInvalidPacketSize
	}
	_ = dst[PacketSize-1] // bounds check elimination

	binary.LittleEndian.PutUint64(dst[0:8], p.SessionTimestampMs)
	binary.LittleEndian.PutUint16(dst[8:10], p.CarID)
	binary.LittleEndian.PutUint16(dst[10:12], p.LapNumber)
	binary.LittleEndian.PutUint32(dst[12:16], math.Float32bits(p.LapDistanceMeters))
	binary.LittleEndian.PutUint32(dst[16:20], math.Float32bits(p.SpeedKmh))
	binary.LittleEndian.PutUint16(dst[20:22], p.RPM)
	dst[22] = byte(p.Gear)
	dst[23] = p.Throttle
	dst[24] = p.Brake
	dst[25] = p.Flags
	dst[26] = p.Reserved[0]
	dst[27] = p.Reserved[1]
	binary.LittleEndian.PutUint32(dst[28:32], math.Float32bits(p.SteeringAngle))
	binary.LittleEndian.PutUint32(dst[32:36], math.Float32bits(p.TireTempFL))
	binary.LittleEndian.PutUint32(dst[36:40], math.Float32bits(p.TireTempFR))
	binary.LittleEndian.PutUint32(dst[40:44], math.Float32bits(p.TireTempRL))
	binary.LittleEndian.PutUint32(dst[44:48], math.Float32bits(p.TireTempRR))
	binary.LittleEndian.PutUint32(dst[48:52], math.Float32bits(p.PosX))
	binary.LittleEndian.PutUint32(dst[52:56], math.Float32bits(p.PosY))
	copy(dst[56:64], p.Padding[:])

	return nil
}

// EncodeArray serializes p directly into a fixed 64-byte array with zero allocations.
func (p *TelemetryPacket) EncodeArray(dst *[PacketSize]byte) {
	_ = p.Encode(dst[:])
}

// Decode deserializes a 64-byte Little-Endian payload from src into dst with zero heap allocations.
func Decode(src []byte, dst *TelemetryPacket) error {
	if len(src) < PacketSize {
		return ErrInvalidPacketSize
	}
	_ = src[PacketSize-1] // bounds check elimination

	dst.SessionTimestampMs = binary.LittleEndian.Uint64(src[0:8])
	dst.CarID = binary.LittleEndian.Uint16(src[8:10])
	dst.LapNumber = binary.LittleEndian.Uint16(src[10:12])
	dst.LapDistanceMeters = math.Float32frombits(binary.LittleEndian.Uint32(src[12:16]))
	dst.SpeedKmh = math.Float32frombits(binary.LittleEndian.Uint32(src[16:20]))
	dst.RPM = binary.LittleEndian.Uint16(src[20:22])
	dst.Gear = int8(src[22])
	dst.Throttle = src[23]
	dst.Brake = src[24]
	dst.Flags = src[25]
	dst.Reserved[0] = src[26]
	dst.Reserved[1] = src[27]
	dst.SteeringAngle = math.Float32frombits(binary.LittleEndian.Uint32(src[28:32]))
	dst.TireTempFL = math.Float32frombits(binary.LittleEndian.Uint32(src[32:36]))
	dst.TireTempFR = math.Float32frombits(binary.LittleEndian.Uint32(src[36:40]))
	dst.TireTempRL = math.Float32frombits(binary.LittleEndian.Uint32(src[40:44]))
	dst.TireTempRR = math.Float32frombits(binary.LittleEndian.Uint32(src[44:48]))
	dst.PosX = math.Float32frombits(binary.LittleEndian.Uint32(src[48:52]))
	dst.PosY = math.Float32frombits(binary.LittleEndian.Uint32(src[52:56]))
	copy(dst.Padding[:], src[56:64])

	return nil
}

// Validate checks that key telemetry channels contain sane finite values.
func (p *TelemetryPacket) Validate() error {
	if p.Throttle > 100 || p.Brake > 100 || p.Gear < -1 || p.Gear > 8 {
		return ErrInvalidTelemetry
	}
	if isInvalidFloat32(p.LapDistanceMeters) ||
		isInvalidFloat32(p.SpeedKmh) ||
		isInvalidFloat32(p.SteeringAngle) ||
		isInvalidFloat32(p.TireTempFL) ||
		isInvalidFloat32(p.TireTempFR) ||
		isInvalidFloat32(p.TireTempRL) ||
		isInvalidFloat32(p.TireTempRR) ||
		isInvalidFloat32(p.PosX) ||
		isInvalidFloat32(p.PosY) {
		return ErrInvalidTelemetry
	}
	return nil
}

func isInvalidFloat32(v float32) bool {
	f := float64(v)
	return math.IsNaN(f) || math.IsInf(f, 0)
}

// Subject returns the hierarchical NATS subject: telemetry.<session_id>.<car_id>.
func Subject(sessionID string, carID uint16) string {
	var buf [64]byte
	return string(AppendSubject(buf[:0], sessionID, carID))
}

// AppendSubject appends "telemetry.<session_id>.<car_id>" to dst without allocating if cap(dst) suffices.
func AppendSubject(dst []byte, sessionID string, carID uint16) []byte {
	dst = append(dst, "telemetry."...)
	dst = append(dst, sessionID...)
	dst = append(dst, '.')
	dst = strconv.AppendUint(dst, uint64(carID), 10)
	return dst
}
