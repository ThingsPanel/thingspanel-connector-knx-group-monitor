package main

import (
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"
)

func TestAddressAndDPT(t *testing.T) {
	ga, e := encodeGroupAddress("1/2/3")
	if e != nil || ga != 0x0a03 {
		t.Fatalf("address=%04x err=%v", ga, e)
	}
	for _, tc := range []struct {
		dpt  string
		data []byte
		want any
	}{{"1.001", []byte{0, 1}, true}, {"5.001", []byte{0, 128}, float64(128) * 100 / 255}, {"9.001", []byte{0, 0, 0x01, 0x19}, float64(2.81)}, {"9.001", []byte{0, 0, 0x87, 0x18}, float64(-2.32)}} {
		got, e := decodeDPT(tc.dpt, tc.data)
		if e != nil || got != tc.want {
			t.Fatalf("%s got=%v want=%v err=%v", tc.dpt, got, tc.want, e)
		}
	}
}
func TestConfigRejectsUnknownDPTAndDuplicate(t *testing.T) {
	base := map[string]any{"gateway_host": "127.0.0.1", "source_id": "lab", "group_points": []any{map[string]any{"address": "1/0/1", "name": "lamp", "dpt": "1.001"}}}
	if _, e := parseConfig(base); e != nil {
		t.Fatal(e)
	}
	bad := clone(base)
	bad["group_points"] = []any{map[string]any{"address": "1/0/1", "name": "a", "dpt": "1.001"}, map[string]any{"address": "1/0/1", "name": "b", "dpt": "5.001"}}
	if _, e := parseConfig(bad); e == nil {
		t.Fatal("expected duplicate address rejection")
	}
}

func TestReadGroupValueWithDeterministicGateway(t *testing.T) {
	addr, e := net.ResolveUDPAddr("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	server, e := net.ListenUDP("udp4", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024)
		n, client, e := server.ReadFromUDP(buf)
		if e != nil {
			done <- e
			return
		}
		if n < 26 || binary.BigEndian.Uint16(buf[2:4]) != serviceConnectRequest {
			done <- errTest("missing connect request")
			return
		}
		channel := byte(7)
		resp := []byte{channel, 0, 8, 1, 127, 0, 0, 1, 0, 0, 4, 4, 0x11, 0x01}
		if _, e = server.WriteToUDP(knxFrame(serviceConnectResponse, resp), client); e != nil {
			done <- e
			return
		}
		n, client, e = server.ReadFromUDP(buf)
		if e != nil {
			done <- e
			return
		}
		if binary.BigEndian.Uint16(buf[2:4]) != serviceTunnelingRequest {
			done <- errTest("missing group read")
			return
		}
		if binary.BigEndian.Uint16(buf[14:16]) != 0x1101 {
			done <- errTest("tunneling request did not use the assigned individual address")
			return
		}
		if _, e = server.WriteToUDP(knxFrame(serviceTunnelingAck, []byte{4, channel, buf[8], 0}), client); e != nil {
			done <- e
			return
		}
		// cEMI group-value response for 1/0/1, DPT 5.001 raw 0x80.
		cemi := []byte{0x29, 0, 0xbc, 0xe0, 0, 1, 0x08, 1, 2, 0, 0x40, 0x80}
		response := append([]byte{4, channel, 0, 0}, cemi...)
		if _, e = server.WriteToUDP(knxFrame(serviceTunnelingRequest, response), client); e != nil {
			done <- e
			return
		}
		done <- nil
	}()
	cfg := knxConfig{host: "127.0.0.1", port: server.LocalAddr().(*net.UDPAddr).Port, sourceID: "lab", timeout: time.Second, points: []groupPoint{{Address: "1/0/1", Name: "lamp", DPT: "5.001"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, e := readGroupValue(ctx, cfg, cfg.points[0])
	if e != nil {
		t.Fatal(e)
	}
	got, e := decodeDPT("5.001", raw)
	if e != nil || got != float64(128)*100/255 {
		t.Fatalf("got=%v err=%v", got, e)
	}
	if ge := <-done; ge != nil {
		t.Fatal(ge)
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }

func TestRejectWrongAckSequence(t *testing.T) {
	addr, e := net.ResolveUDPAddr("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	server, e := net.ListenUDP("udp4", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024)
		n, client, e := server.ReadFromUDP(buf)
		if e != nil {
			done <- e
			return
		}
		if n < 26 || binary.BigEndian.Uint16(buf[2:4]) != serviceConnectRequest {
			done <- errTest("missing connect request")
			return
		}
		channel := byte(7)
		resp := []byte{channel, 0, 8, 1, 127, 0, 0, 1, 0, 0, 4, 4, 0x11, 0x01}
		if _, e = server.WriteToUDP(knxFrame(serviceConnectResponse, resp), client); e != nil {
			done <- e
			return
		}
		n, client, e = server.ReadFromUDP(buf)
		if e != nil {
			done <- e
			return
		}
		if binary.BigEndian.Uint16(buf[2:4]) != serviceTunnelingRequest {
			done <- errTest("missing group read")
			return
		}
		if binary.BigEndian.Uint16(buf[14:16]) != 0x1101 {
			done <- errTest("tunneling request did not use the assigned individual address")
			return
		}
		if _, e = server.WriteToUDP(knxFrame(serviceTunnelingAck, []byte{4, channel, 17, 0}), client); e != nil {
			done <- e
			return
		}
		// cEMI group-value response for 1/0/1, DPT 5.001 raw 0x80.
		cemi := []byte{0x29, 0, 0xbc, 0xe0, 0, 1, 0x08, 1, 2, 0, 0x40, 0x80}
		response := append([]byte{4, channel, 0, 0}, cemi...)
		if _, e = server.WriteToUDP(knxFrame(serviceTunnelingRequest, response), client); e != nil {
			done <- e
			return
		}
		done <- nil
	}()
	cfg := knxConfig{host: "127.0.0.1", port: server.LocalAddr().(*net.UDPAddr).Port, sourceID: "lab", timeout: time.Second, points: []groupPoint{{Address: "1/0/1", Name: "lamp", DPT: "5.001"}}}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, e := readGroupValue(ctx, cfg, cfg.points[0])
	if e == nil {
		t.Fatalf("wrong ACK sequence accepted: %x", raw)
	}
}
