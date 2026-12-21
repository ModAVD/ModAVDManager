package report

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"modavd/internal/engine"
	"modavd/internal/root"
)

const (
	hostFrameTimeout   = 3 * time.Second
	hostFrameMaxBytes  = 32 << 20
	hostFrameMaxPixels = 16 << 20
	hostFrameRPC       = "/android.emulation.control.EmulatorController/getScreenshot"
)

// hostFrame is best effort. Never include a transport error, server error text,
// authorization header, or discovery file contents in the report.
func (c *collector) hostFrame(liveDir, name string) {
	i, ok := instanceIndexOf(name)
	if !ok || c.instanceEngine(i) != engine.Next {
		c.L("  宿主帧：仅新引擎支持，跳过")
		return
	}
	if c.liveGate(name) != nil {
		return
	}

	p := c.permits[i]
	address, token, ok := c.hostFrameEndpoint(i, p)
	if !ok {
		c.L("  宿主帧：没有本实例可用的 gRPC 截图端点")
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, hostFrameTimeout)
	defer cancel()
	raw, err := requestHostFrame(ctx, address, token)
	if c.liveGate(name) != nil {
		return
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		c.L("  宿主帧：gRPC 截图超时")
		return
	case err != nil:
		c.L("  宿主帧：gRPC 截图失败或返回的图像无效")
		return
	}
	hostImage, err := decodeFramePNG(bytes.NewReader(raw))
	if err != nil {
		c.L("  宿主帧：gRPC 截图失败或返回的图像无效")
		return
	}
	if err := os.WriteFile(filepath.Join(liveDir, "screen-"+name+"-host.png"), raw, 0600); err != nil {
		c.L("  宿主帧：截图写入失败")
		return
	}
	guest, err := os.Open(filepath.Join(liveDir, "screen-"+name+".png"))
	if err != nil {
		c.L("  客体截图和宿主帧：没有有效的客体截图，未比较")
		return
	}
	defer guest.Close()
	guestImage, err := decodeFramePNG(guest)
	if err != nil {
		c.L("  客体截图和宿主帧：没有有效的客体截图，未比较")
		return
	}
	if hostImage.Bounds().Size() != guestImage.Bounds().Size() {
		c.L("  客体截图和宿主帧：尺寸不同，未比较")
		return
	}
	mean, changed := frameDifference(guestImage, hostImage)
	if mean > 8 || changed > 0.05 {
		c.L(fmt.Sprintf("  客体截图和宿主帧：差异大（宿主拼合可能有问题；不同采集时刻也可能造成差异，平均通道差 %.1f，明显差异像素 %.1f%%）", mean, changed*100))
	} else {
		c.L(fmt.Sprintf("  客体截图和宿主帧：一致（平均通道差 %.1f，明显差异像素 %.1f%%）", mean, changed*100))
	}
}

// hostFrameEndpoint only sends the live process's existing token back to its
// own loopback listener. Never try an unverified port or a proxy.
func (c *collector) hostFrameEndpoint(i int, permit livePermit) (string, string, bool) {
	spec, _ := engine.For(engine.Next)
	path := filepath.Join(c.root, spec.LocalAppDataRel, "Temp", "avd", "running", fmt.Sprintf("pid_%d.ini", permit.pid))
	file, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(permit.started) {
		return "", "", false
	}
	const maxRegistrationBytes = 1 << 20
	b, err := io.ReadAll(io.LimitReader(file, maxRegistrationBytes+1))
	if err != nil || len(b) > maxRegistrationBytes {
		return "", "", false
	}
	avdDir := filepath.Join(c.root, root.AvdDir, root.AvdName(i)+".avd")
	port, token, ok := hostFrameRegistration(b, avdDir, permit.consolePort)
	if !ok {
		return "", "", false
	}
	listeners, err := c.h.Listeners()
	if err != nil {
		return "", "", false
	}
	addr := hostFrameListener(listeners, port, permit.pid)
	if addr == "" {
		return "", "", false
	}
	return net.JoinHostPort(addr, strconv.Itoa(port)), token, true
}

func hostFrameRegistration(b []byte, avdDir string, console int) (int, string, bool) {
	var token string
	var port int
	var haveDir bool
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "avd.dir":
			if !strings.EqualFold(filepath.Clean(v), filepath.Clean(avdDir)) {
				return 0, "", false
			}
			haveDir = true
		case "grpc.port":
			n, err := strconv.Atoi(v)
			if err != nil || n != console+2 || n < 1 || n > 65535 {
				return 0, "", false
			}
			port = n
		case "grpc.token":
			if token != "" || v == "" || len(v) > 1024 || strings.ContainsAny(v, " \t\r\n") {
				return 0, "", false
			}
			token = v
		}
	}
	return port, token, haveDir && port != 0 && token != ""
}

func hostFrameListener(listeners []Listener, port int, pid uint32) string {
	for _, addr := range []string{"127.0.0.1", "::1"} {
		found, conflict := false, false
		for _, l := range listeners {
			if l.Port != port || l.Addr != addr {
				continue
			}
			if l.PID == pid {
				found = true
			} else {
				conflict = true
			}
		}
		if found && !conflict {
			return addr
		}
	}
	return ""
}

// Only the unary PNG RPC is needed, using the existing Go HTTP/2 transport.
// An empty ImageFormat selects PNG, display 0, native size and inline bytes.
// A gRPC message is compression byte + big-endian size + protobuf payload.
func requestHostFrame(ctx context.Context, address, token string) ([]byte, error) {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: protocols}
	defer tr.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+hostFrameRPC, bytes.NewReader(make([]byte, 5)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	req.Header.Set("Grpc-Timeout", strconv.Itoa(int(hostFrameTimeout.Milliseconds()))+"m")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := tr.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/grpc") {
		return nil, errors.New("not a gRPC response")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, hostFrameMaxBytes+6))
	if err != nil {
		return nil, err
	}
	if len(b) < 5 || len(b) > hostFrameMaxBytes+5 || b[0] != 0 || uint32(len(b)-5) != binary.BigEndian.Uint32(b[1:5]) || res.Trailer.Get("Grpc-Status") != "0" {
		return nil, errors.New("invalid or unsuccessful gRPC response")
	}
	return imageFromScreenshotProto(b[5:])
}

// The Image reply's bytes image = 4 holds the PNG. Ignore other protobuf
// fields, rejecting malformed encodings and duplicate image fields.
func imageFromScreenshotProto(b []byte) ([]byte, error) {
	var pngBytes []byte
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 || tag>>3 == 0 || tag>>3 >= 1<<29 {
			return nil, errors.New("invalid screenshot protobuf")
		}
		b = b[n:]
		var size uint64
		switch tag & 7 {
		case 0:
			_, n = binary.Uvarint(b)
			if n <= 0 {
				return nil, errors.New("invalid protobuf integer")
			}
			size = uint64(n)
		case 1:
			size = 8
		case 2:
			size, n = binary.Uvarint(b)
			if n <= 0 {
				return nil, errors.New("invalid protobuf length")
			}
			b = b[n:]
		case 5:
			size = 4
		default:
			return nil, errors.New("unsupported protobuf field")
		}
		if size > uint64(len(b)) {
			return nil, errors.New("short protobuf field")
		}
		if tag>>3 == 4 {
			if tag&7 != 2 || pngBytes != nil {
				return nil, errors.New("invalid PNG field")
			}
			pngBytes = b[:size]
		}
		b = b[size:]
	}
	if len(pngBytes) == 0 {
		return nil, errors.New("empty screenshot")
	}
	return pngBytes, nil
}

func decodeFramePNG(r io.Reader) (image.Image, error) {
	// DecodeConfig guards memory before decoding; buffer only bounded PNG bytes.
	b, err := io.ReadAll(io.LimitReader(r, hostFrameMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > hostFrameMaxBytes {
		return nil, errors.New("screenshot is too large")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width == 0 || cfg.Height == 0 || cfg.Height > hostFrameMaxPixels/cfg.Width {
		return nil, errors.New("invalid screenshot dimensions")
	}
	return png.Decode(bytes.NewReader(b))
}

// Report both mean 8-bit RGB channel error and the fraction of pixels with
// any channel differing by over 32. Ignore alpha: it is not display content.
func frameDifference(a, b image.Image) (mean, changed float64) {
	ar, br := a.Bounds(), b.Bounds()
	var total, different uint64
	for y := range ar.Dy() {
		for x := range ar.Dx() {
			c1 := color.NRGBAModel.Convert(a.At(ar.Min.X+x, ar.Min.Y+y)).(color.NRGBA)
			c2 := color.NRGBAModel.Convert(b.At(br.Min.X+x, br.Min.Y+y)).(color.NRGBA)
			delta := func(x, y uint8) uint32 { return uint32(max(x, y) - min(x, y)) }
			dr, dg, db := delta(c1.R, c2.R), delta(c1.G, c2.G), delta(c1.B, c2.B)
			total += uint64(dr + dg + db)
			if max(dr, dg, db) > 32 {
				different++
			}
		}
	}
	count := float64(ar.Dx() * ar.Dy())
	return float64(total) / (3 * count), float64(different) / count
}
