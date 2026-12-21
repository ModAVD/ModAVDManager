package report

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestHostFrameRequest(t *testing.T) {
	var wanted bytes.Buffer
	if err := png.Encode(&wanted, image.NewRGBA(image.Rect(0, 0, 2, 1))); err != nil {
		t.Fatal(err)
	}
	msg := binary.AppendUvarint([]byte{0x0a, 0x00, 0x22}, uint64(wanted.Len()))
	msg = append(msg, wanted.Bytes()...)
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(msg)))
	frame = append(frame, msg...)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	s := &http.Server{Protocols: protocols, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if r.ProtoMajor != 2 || r.Method != "POST" || r.URL.Path != hostFrameRPC ||
			r.Header.Get("Authorization") != "Bearer sample" || err != nil || !bytes.Equal(b, make([]byte, 5)) {
			t.Error("not an authenticated native-size display 0 PNG request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/grpc")
		w.Header().Set("Trailer", "Grpc-Status")
		if _, err := w.Write(frame); err != nil {
			t.Error(err)
		}
		w.Header().Set("Grpc-Status", "0")
	})}
	go s.Serve(l)
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, err := requestHostFrame(ctx, l.Addr().String(), "sample")
	if err != nil || !bytes.Equal(got, wanted.Bytes()) {
		t.Fatalf("screenshot response: %v, %d bytes", err, len(got))
	}
}

func TestHostFrameRegistrationAndListener(t *testing.T) {
	const prefix = "avd.dir=test/mas_2.avd\ngrpc.port=12345\ngrpc.token=sample\n"
	got, token, ok := hostFrameRegistration([]byte(prefix), "test/mas_2.avd", 12343)
	if !ok || got != 12345 || token != "sample" {
		t.Fatal("matching registration not accepted")
	}
	for _, text := range []string{prefix + "avd.dir=other/mas_2.avd\n", prefix + "grpc.port=12346\n", prefix + "grpc.token=sample\n", "grpc.port=12345\ngrpc.token=sample\n"} {
		if _, _, ok := hostFrameRegistration([]byte(text), "test/mas_2.avd", 12343); ok {
			t.Fatal("ambiguous registration accepted")
		}
	}
	verified := Listener{Addr: "127.0.0.1", Port: 12345, PID: 17}
	bad := Listener{Addr: "127.0.0.1", Port: 12345, PID: 99}
	if hostFrameListener([]Listener{verified}, 12345, 17) != "127.0.0.1" ||
		hostFrameListener([]Listener{verified, bad}, 12345, 17) != "" ||
		hostFrameListener([]Listener{{Addr: "::1", Port: 12345, PID: 17}}, 12345, 17) != "::1" {
		t.Fatal("loopback ownership check failed")
	}
}

func TestHostFrameComparison(t *testing.T) {
	a := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	b := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	a.SetNRGBA(1, 0, color.NRGBA{R: 96, A: 255})
	b.SetNRGBA(1, 0, color.NRGBA{A: 255})
	if mean, changed := frameDifference(a, a); mean != 0 || changed != 0 {
		t.Fatalf("same: %v, %v", mean, changed)
	}
	if mean, changed := frameDifference(a, b); mean != 16 || changed != 0.5 {
		t.Fatalf("different: %v, %v", mean, changed)
	}
	for _, msg := range [][]byte{{0x22, 0x02, 0x01}, {0x22, 0x01, 0x00, 0x22, 0x01, 0x00}, {0x23}} {
		if _, err := imageFromScreenshotProto(msg); err == nil {
			t.Fatal("accepted malformed reply")
		}
	}
}
