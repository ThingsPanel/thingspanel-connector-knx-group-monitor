package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"time"
)

const (
	knxHeaderSize                  = 6
	serviceConnectRequest          = 0x0205
	serviceConnectResponse         = 0x0206
	serviceConnectionStateRequest  = 0x0207
	serviceConnectionStateResponse = 0x0208
	serviceDisconnectRequest       = 0x0209
	serviceDisconnectResponse      = 0x020a
	serviceTunnelingRequest        = 0x0420
	serviceTunnelingAck            = 0x0421
	knxMaxFrame                    = 4096
)

type groupPoint struct {
	Address      string `json:"address"`
	WriteAddress string `json:"write_address"`
	Name         string `json:"name"`
	DPT          string `json:"dpt"`
}
type knxConfig struct {
	host     string
	port     int
	sourceID string
	timeout  time.Duration
	points   []groupPoint
}

func Schema() map[string]any {
	return map[string]any{"type": "object", "title": "KNXnet/IP 接入点", "required": []string{"gateway_host", "source_id", "group_points"}, "properties": map[string]any{
		"enable_control": map[string]any{"type": "boolean", "default": false, "title": "明确授权组写入"},
		"gateway_host":   map[string]any{"type": "string", "title": "KNXnet/IP 网关地址"},
		"gateway_port":   map[string]any{"type": "integer", "title": "KNXnet/IP 端口", "default": 3671, "minimum": 1, "maximum": 65535},
		"source_id":      map[string]any{"type": "string", "title": "接入点唯一编号"},
		"timeout_ms":     map[string]any{"type": "integer", "title": "每点读取超时（毫秒）", "default": 1500, "minimum": 100, "maximum": 10000},
		"group_points":   map[string]any{"type": "array", "title": "ETS 组地址点表（JSON）", "description": "每项包含 address（例如 1/0/1）、name、dpt（1.001、5.001、9.001 或 14.056）"},
	}}
}

func parseConfig(raw map[string]any) (knxConfig, error) {
	host := value(raw, "gateway_host")
	if host == "" {
		return knxConfig{}, errors.New("gateway_host is required")
	}
	port, e := intConfig(raw, "gateway_port", 3671)
	if e != nil || port < 1 || port > 65535 {
		return knxConfig{}, errors.New("gateway_port must be 1..65535")
	}
	tms, e := intConfig(raw, "timeout_ms", 1500)
	if e != nil || tms < 100 || tms > 10000 {
		return knxConfig{}, errors.New("timeout_ms must be 100..10000")
	}
	source := value(raw, "source_id")
	if source == "" {
		return knxConfig{}, errors.New("source_id is required")
	}
	var points []groupPoint
	switch v := raw["group_points"].(type) {
	case []any:
		b, _ := json.Marshal(v)
		e = json.Unmarshal(b, &points)
	case string:
		e = json.Unmarshal([]byte(v), &points)
	default:
		e = errors.New("group_points must be a JSON array")
	}
	if e != nil || len(points) == 0 {
		return knxConfig{}, errors.New("group_points must contain at least one point")
	}
	seen := map[string]bool{}
	for i := range points {
		p := &points[i]
		p.Address = strings.TrimSpace(p.Address)
		p.Name = strings.TrimSpace(p.Name)
		p.DPT = strings.TrimSpace(p.DPT)
		if _, e := encodeGroupAddress(p.Address); e != nil {
			return knxConfig{}, fmt.Errorf("group_points[%d].address: %w", i, e)
		}
		if p.Name == "" || seen[p.Address] {
			return knxConfig{}, fmt.Errorf("group_points[%d] has empty name or duplicate address", i)
		}
		seen[p.Address] = true
		switch p.DPT {
		case "1.001", "5.001", "9.001", "14.056":
		default:
			return knxConfig{}, fmt.Errorf("group_points[%d].dpt %q is unsupported", i, p.DPT)
		}
	}
	return knxConfig{host: host, port: port, sourceID: source, timeout: time.Duration(tms) * time.Millisecond, points: points}, nil
}

func encodeGroupAddress(s string) (uint16, error) {
	p := strings.Split(s, "/")
	if len(p) != 3 {
		return 0, fmt.Errorf("invalid 3-level group address %q", s)
	}
	a := make([]int, 3)
	for i := range p {
		n, e := strconv.Atoi(p[i])
		if e != nil || n < 0 {
			return 0, fmt.Errorf("invalid group address %q", s)
		}
		a[i] = n
	}
	if a[0] > 31 || a[1] > 7 || a[2] > 255 {
		return 0, fmt.Errorf("group address %q is out of range", s)
	}
	return uint16(a[0]<<11 | a[1]<<8 | a[2]), nil
}

func Discover(ctx context.Context, raw map[string]any) ([]Device, error) {
	c, e := parseConfig(raw)
	if e != nil {
		return nil, e
	}
	out := make([]Device, 0, len(c.points))
	for _, p := range c.points {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		out = append(out, Device{ID: p.Address, Name: p.Name, Description: "KNX group address " + p.Address + " (DPT " + p.DPT + ")"})
	}
	return out, nil
}

func Collect(ctx context.Context, raw map[string]any) (map[string]map[string]any, error) {
	c, e := parseConfig(raw)
	if e != nil {
		return nil, e
	}
	out := map[string]map[string]any{}
	for _, p := range c.points {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		data, e := readGroupValue(ctx, c, p)
		if e != nil {
			return nil, fmt.Errorf("read %s: %w", p.Address, e)
		}
		v, e := decodeDPT(p.DPT, data)
		if e != nil {
			return nil, fmt.Errorf("decode %s %s: %w", p.Address, p.DPT, e)
		}
		out[p.Address] = map[string]any{"group_address": p.Address, "dpt": p.DPT, "value": v}
	}
	return out, nil
}

func knxFrame(service uint16, payload []byte) []byte {
	b := make([]byte, knxHeaderSize+len(payload))
	b[0] = 6
	b[1] = 0x10
	binary.BigEndian.PutUint16(b[2:4], service)
	binary.BigEndian.PutUint16(b[4:6], uint16(len(b)))
	copy(b[6:], payload)
	return b
}
func readFrame(c net.Conn, deadline time.Time) (uint16, []byte, error) {
	if e := c.SetReadDeadline(deadline); e != nil {
		return 0, nil, e
	}
	b := make([]byte, knxMaxFrame)
	n, e := c.Read(b)
	if e != nil {
		return 0, nil, e
	}
	if n < 6 || b[0] != 6 || b[1] != 0x10 {
		return 0, nil, errors.New("invalid KNXnet/IP header")
	}
	size := int(binary.BigEndian.Uint16(b[4:6]))
	if size != n || size > knxMaxFrame {
		return 0, nil, fmt.Errorf("invalid KNXnet/IP frame length %d (datagram %d)", size, n)
	}
	return binary.BigEndian.Uint16(b[2:4]), append([]byte(nil), b[6:n]...), nil
}

func readGroupValue(ctx context.Context, cfg knxConfig, p groupPoint) ([]byte, error) {
	return exchangeGroup(ctx, cfg, p, nil)
}
func exchangeGroup(ctx context.Context, cfg knxConfig, p groupPoint, write []byte) ([]byte, error) {
	remote, e := net.ResolveUDPAddr("udp4", net.JoinHostPort(cfg.host, strconv.Itoa(cfg.port)))
	if e != nil {
		return nil, e
	}
	route, e := net.DialUDP("udp4", nil, remote)
	if e != nil {
		return nil, e
	}
	localIP := route.LocalAddr().(*net.UDPAddr).IP
	route.Close()
	udp, e := net.ListenUDP("udp4", &net.UDPAddr{IP: localIP})
	if e != nil {
		return nil, e
	}
	defer udp.Close()
	conn := &endpointConn{UDPConn: udp, remote: remote}
	controlEndpoint := remote
	deadline := time.Now().Add(cfg.timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	local := conn.LocalAddr().(*net.UDPAddr)
	ip := local.IP.To4()
	if ip == nil {
		return nil, errors.New("KNXnet/IP IPv4 tunneling requires an IPv4 local address")
	}
	req := make([]byte, 20)
	req[0] = 0x08
	req[1] = 0x01
	copy(req[2:6], ip)
	binary.BigEndian.PutUint16(req[6:8], uint16(local.Port))
	req[8] = 0x08
	req[9] = 0x01
	copy(req[10:14], ip)
	binary.BigEndian.PutUint16(req[14:16], uint16(local.Port))
	req[16] = 0x04
	req[17] = 0x04
	req[18] = 0x02
	req[19] = 0x00
	if e = writeFrame(conn, knxFrame(serviceConnectRequest, req)); e != nil {
		return nil, e
	}
	svc, payload, e := readFrame(conn, deadline)
	if e != nil {
		return nil, fmt.Errorf("connect response: %w", e)
	}
	if svc != serviceConnectResponse || len(payload) != 14 || payload[1] != 0 {
		return nil, fmt.Errorf("KNX gateway refused tunneling (service 0x%04x)", svc)
	}
	channel := payload[0]
	individualAddress := uint16(0)
	if payload[10] != 4 || payload[11] != 4 {
		return nil, errors.New("invalid tunneling CRD")
	}
	individualAddress = binary.BigEndian.Uint16(payload[12:14])
	if payload[2] != 8 || payload[3] != 1 {
		return nil, errors.New("invalid data HPAI")
	}
	dataIP := net.IP(payload[4:8])
	dataPort := int(binary.BigEndian.Uint16(payload[8:10]))
	if dataIP.IsUnspecified() {
		dataIP = controlEndpoint.IP
	}
	if dataPort == 0 {
		dataPort = controlEndpoint.Port
	}
	conn.remote = &net.UDPAddr{IP: dataIP, Port: dataPort}
	defer func() {
		body := append([]byte{channel, 0}, req[:8]...)
		_, _ = udp.WriteToUDP(knxFrame(serviceDisconnectRequest, body), controlEndpoint)
	}()
	ga, e := encodeGroupAddress(p.Address)
	if e != nil {
		return nil, e
	}
	cemi := make([]byte, adataLen(p.DPT))
	cemi[0] = 0x11
	cemi[1] = 0
	cemi[2] = 0xbc
	cemi[3] = 0xe0
	binary.BigEndian.PutUint16(cemi[4:6], individualAddress)
	binary.BigEndian.PutUint16(cemi[6:8], ga)
	cemi[8] = byte(len(cemi) - 10)
	cemi[9] = 0x00 // GroupValueRead APCI
	if write != nil {
		cemi = append(cemi[:9], write...)
		cemi[8] = byte(len(write) - 1)
	}
	payloadOut := append([]byte{4, channel, 0, 0}, cemi...)
	if e = writeFrame(conn, knxFrame(serviceTunnelingRequest, payloadOut)); e != nil {
		return nil, e
	}
	acked := false
	expectedSequence := byte(0)
	for {
		svc, payload, e = readFrame(conn, deadline)
		if e != nil {
			return nil, fmt.Errorf("wait group response: %w", e)
		}
		if svc == serviceTunnelingAck {
			if len(payload) != 4 || payload[0] != 4 || payload[1] != channel || payload[2] != 0 || payload[3] != 0 {
				return nil, errors.New("tunneling ACK channel, sequence or status invalid")
			}
			acked = true
			if write != nil {
				return nil, nil
			}
			continue
		}
		if svc != serviceTunnelingRequest {
			continue
		}
		if len(payload) < 4 || payload[0] != 4 || payload[1] != channel || payload[3] != 0 {
			return nil, errors.New("invalid tunneling request header")
		}
		sequence := payload[2]
		if sequence != expectedSequence {
			if expectedSequence > 0 && sequence == expectedSequence-1 {
				_ = writeFrame(conn, knxFrame(serviceTunnelingAck, []byte{4, channel, sequence, 0}))
				continue
			}
			return nil, errors.New("unexpected inbound sequence")
		}
		if e = writeFrame(conn, knxFrame(serviceTunnelingAck, []byte{4, channel, sequence, 0})); e != nil {
			return nil, e
		}
		expectedSequence++
		msg := payload[4:]
		if len(msg) < 2 {
			continue
		}
		offset := 2 + int(msg[1])
		if len(msg) < offset+9 {
			continue
		}
		msg = append([]byte{msg[0], 0}, msg[offset:]...)
		if msg[0] != 0x29 {
			continue
		}
		if msg[3]&0x80 == 0 {
			continue
		}
		if binary.BigEndian.Uint16(msg[6:8]) != ga {
			continue
		}
		if int(msg[8])+10 != len(msg) {
			return nil, errors.New("invalid cEMI APDU length")
		}
		apci := uint16(msg[9]&3)<<8 | uint16(msg[10]&0xc0)
		if apci != 0x40 {
			continue
		}
		if !acked {
			return nil, errors.New("group response arrived before request ACK")
		}
		return append([]byte(nil), msg[9:]...), nil
	}

}
func adataLen(string) int { return 11 }
func writeFrame(c net.Conn, b []byte) error {
	if e := c.SetWriteDeadline(time.Now().Add(2 * time.Second)); e != nil {
		return e
	}
	_, e := c.Write(b)
	return e
}

func decodeDPT(dpt string, b []byte) (any, error) {
	if len(b) < 1 {
		return nil, errors.New("empty APDU")
	}
	switch dpt {
	case "1.001":
		return b[len(b)-1]&1 == 1, nil
	case "5.001":
		if len(b) < 2 {
			return nil, errors.New("DPT 5.001 payload too short")
		}
		return float64(b[len(b)-1]) * 100 / 255, nil
	case "9.001":
		if len(b) < 3 {
			return nil, errors.New("DPT 9.001 payload too short")
		}
		hi, lo := b[len(b)-2], b[len(b)-1]
		if hi == 0x7f && lo == 0xff {
			return nil, errors.New("DPT 9.001 invalid-data marker")
		}
		mant := int16(uint16(hi&0x07)<<8 | uint16(lo))
		if hi&0x80 != 0 {
			mant -= 2048
		}
		return float64(int64(mant)<<((hi>>3)&0x0f)) * 0.01, nil
	case "14.056":
		if len(b) < 5 {
			return nil, errors.New("DPT 14.056 payload too short")
		}
		bits := binary.BigEndian.Uint32(b[len(b)-4:])
		return float64(math.Float32frombits(bits)), nil
	}
	return nil, fmt.Errorf("unsupported DPT %s", dpt)
}

func readFull(c net.Conn, b []byte) (int, error) {
	n := 0
	for n < len(b) {
		k, e := c.Read(b[n:])
		n += k
		if e != nil {
			return n, e
		}
		if k == 0 {
			return n, errors.New("connection closed before full frame")
		}
	}
	return n, nil
}

// endpointConn preserves the advertised local UDP endpoint while switching to the returned data HPAI.
type endpointConn struct {
	*net.UDPConn
	remote *net.UDPAddr
}

func (c *endpointConn) Write(b []byte) (int, error) { return c.WriteToUDP(b, c.remote) }
func (c *endpointConn) Read(b []byte) (int, error) {
	for {
		n, peer, e := c.ReadFromUDP(b)
		if e != nil {
			return n, e
		}
		if peer.IP.Equal(c.remote.IP) && peer.Port == c.remote.Port {
			return n, nil
		}
	}
}
