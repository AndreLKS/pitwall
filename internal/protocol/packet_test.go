package protocol

import (
	"errors"
	"math"
	"testing"
	"unsafe"
)

func TestStructSizeAndAlignment(t *testing.T) {
	if got := unsafe.Sizeof(TelemetryPacket{}); got != PacketSize {
		t.Fatalf("unsafe.Sizeof(TelemetryPacket) = %d, want %d (must be naturally aligned with zero hidden padding)", got, PacketSize)
	}

	var p TelemetryPacket
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"SessionTimestampMs", unsafe.Offsetof(p.SessionTimestampMs), 0},
		{"CarID", unsafe.Offsetof(p.CarID), 8},
		{"LapNumber", unsafe.Offsetof(p.LapNumber), 10},
		{"LapDistanceMeters", unsafe.Offsetof(p.LapDistanceMeters), 12},
		{"SpeedKmh", unsafe.Offsetof(p.SpeedKmh), 16},
		{"RPM", unsafe.Offsetof(p.RPM), 20},
		{"Gear", unsafe.Offsetof(p.Gear), 22},
		{"Throttle", unsafe.Offsetof(p.Throttle), 23},
		{"Brake", unsafe.Offsetof(p.Brake), 24},
		{"Flags", unsafe.Offsetof(p.Flags), 25},
		{"Reserved", unsafe.Offsetof(p.Reserved), 26},
		{"SteeringAngle", unsafe.Offsetof(p.SteeringAngle), 28},
		{"TireTempFL", unsafe.Offsetof(p.TireTempFL), 32},
		{"TireTempFR", unsafe.Offsetof(p.TireTempFR), 36},
		{"TireTempRL", unsafe.Offsetof(p.TireTempRL), 40},
		{"TireTempRR", unsafe.Offsetof(p.TireTempRR), 44},
		{"PosX", unsafe.Offsetof(p.PosX), 48},
		{"PosY", unsafe.Offsetof(p.PosY), 52},
		{"Padding", unsafe.Offsetof(p.Padding), 56},
	}

	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("offset(%s) = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	want := TelemetryPacket{
		SessionTimestampMs: 1_730_652_345_678,
		CarID:              44,
		LapNumber:          17,
		LapDistanceMeters:  3124.75,
		SpeedKmh:           318.5,
		RPM:                11850,
		Gear:               8,
		Throttle:           100,
		Brake:              0,
		Flags:              SourceReplayer | FlagDRSActive,
		Reserved:           [2]byte{ProtocolVersion, 0},
		SteeringAngle:      -0.235,
		TireTempFL:         98.4,
		TireTempFR:         102.1,
		TireTempRL:         95.8,
		TireTempRR:         99.2,
		PosX:               -421.5,
		PosY:               812.25,
		Padding:            [8]byte{1, 2, 3, 4, 5, 6, 7, 8},
	}

	var buf [PacketSize]byte
	want.EncodeArray(&buf)

	var got TelemetryPacket
	if err := Decode(buf[:], &got); err != nil {
		t.Fatalf("Decode() unexpected error: %v", err)
	}

	if got != want {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", got, want)
	}

	// Verify reverse gear (-1) sign preservation
	want.Gear = -1
	want.Throttle = 15
	want.Brake = 80
	want.EncodeArray(&buf)
	if err := Decode(buf[:], &got); err != nil {
		t.Fatalf("Decode() reverse gear error: %v", err)
	}
	if got.Gear != -1 {
		t.Fatalf("got.Gear = %d, want -1", got.Gear)
	}
}

func TestDecodeErrorsAndValidation(t *testing.T) {
	var pkt TelemetryPacket
	if err := Decode(make([]byte, PacketSize-1), &pkt); !errors.Is(err, ErrInvalidPacketSize) {
		t.Fatalf("expected ErrInvalidPacketSize, got %v", err)
	}

	if err := pkt.Encode(make([]byte, PacketSize-1)); !errors.Is(err, ErrInvalidPacketSize) {
		t.Fatalf("expected ErrInvalidPacketSize on Encode, got %v", err)
	}

	dec, err := NewDecoder("native")
	if err != nil {
		t.Fatalf("NewDecoder(native) error: %v", err)
	}

	bad := TelemetryPacket{Throttle: 101}
	var buf [PacketSize]byte
	bad.EncodeArray(&buf)
	if err := dec.Decode(buf[:], &pkt); !errors.Is(err, ErrInvalidTelemetry) {
		t.Fatalf("expected ErrInvalidTelemetry for throttle=101, got %v", err)
	}

	nanPkt := TelemetryPacket{SpeedKmh: float32(math.NaN())}
	nanPkt.EncodeArray(&buf)
	if err := dec.Decode(buf[:], &pkt); !errors.Is(err, ErrInvalidTelemetry) {
		t.Fatalf("expected ErrInvalidTelemetry for NaN speed, got %v", err)
	}
}

func TestSubjectFormatting(t *testing.T) {
	if got := Subject("interlagos_2024", 1); got != "telemetry.interlagos_2024.1" {
		t.Fatalf("Subject() = %q, want %q", got, "telemetry.interlagos_2024.1")
	}
}

func TestZeroAllocEncodeDecode(t *testing.T) {
	pkt := TelemetryPacket{
		SessionTimestampMs: 123456,
		CarID:              1,
		LapNumber:          3,
		LapDistanceMeters:  1200.5,
		SpeedKmh:           285.0,
		RPM:                11200,
		Gear:               7,
		Throttle:           100,
		Brake:              0,
		Reserved:           [2]byte{ProtocolVersion, 0},
	}
	var buf [PacketSize]byte
	var out TelemetryPacket
	subBuf := make([]byte, 0, 64)

	encAllocs := testing.AllocsPerRun(1000, func() {
		pkt.EncodeArray(&buf)
	})
	if encAllocs != 0 {
		t.Fatalf("EncodeArray allocated %.2f times/op, want 0", encAllocs)
	}

	decAllocs := testing.AllocsPerRun(1000, func() {
		_ = Decode(buf[:], &out)
	})
	if decAllocs != 0 {
		t.Fatalf("Decode allocated %.2f times/op, want 0", decAllocs)
	}

	subAllocs := testing.AllocsPerRun(1000, func() {
		subBuf = AppendSubject(subBuf[:0], "interlagos_2024", out.CarID)
	})
	if subAllocs != 0 {
		t.Fatalf("AppendSubject allocated %.2f times/op, want 0", subAllocs)
	}
}

func BenchmarkEncode(b *testing.B) {
	pkt := TelemetryPacket{CarID: 1, SpeedKmh: 310.5, RPM: 11500, Gear: 7, Throttle: 100}
	var buf [PacketSize]byte
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pkt.EncodeArray(&buf)
	}
}

func BenchmarkDecode(b *testing.B) {
	pkt := TelemetryPacket{CarID: 1, SpeedKmh: 310.5, RPM: 11500, Gear: 7, Throttle: 100}
	var buf [PacketSize]byte
	pkt.EncodeArray(&buf)
	var out TelemetryPacket
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Decode(buf[:], &out)
	}
}
